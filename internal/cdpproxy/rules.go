package cdpproxy

// CDP rewrite rules (clients must not be able to bring instance windows to the foreground) and fast parsing / rewriting of message envelopes.

import (
	"bytes"
	"encoding/json"
	"strconv"

	"github.com/bugstan/wingrid/internal/i18n"
)

// NewTabRefused is the error text when the proxy refuses to open a new tab (CDP Target.createTarget, HTTP /json/new).
var NewTabRefused = i18n.Text{
	En: "instances only allow reusing existing tabs: the proxy refused to open a new tab (an instance is an app window, so a new tab would open a normal window outside the slots)",
	Zh: "实例只允许复用已有标签页：代理拒绝新建标签页（实例是应用窗口，新建标签页会另开不在格子里的普通窗口）",
}

// WindowCmdRefused is the error text when the proxy refuses a command that would open another window, activate a window or let a page bypass the proxy and use CDP directly.
var WindowCmdRefused = i18n.Text{
	En: "instances do not allow opening other windows or bypassing the proxy: the proxy refused this command (it would open a window outside the slots, take the foreground, or let a page send CDP commands without the proxy)",
	Zh: "实例不允许另开窗口或绕过代理：代理拒绝此命令（会打开不在格子里的窗口、抢前台，或让页面绕过代理直接发 CDP 命令）",
}

// refusedMethods are always refused:
//
//	Target.exposeDevToolsProtocol: gives the page a direct window.cdp channel; commands sent through it (createTarget, bringToFront and so on) would not pass the proxy checks;
//	PWA.launch / launchFilesInApp / openCurrentPageInApp / install / changeAppUserSettings: open another app window, or change app settings so that later navigations open in an app window;
//	FedCm.openUrl / clickDialogButton: open the terms URL or a sign-in popup;
//	Browser.executeBrowserCommand: runs browser UI commands (pops up browser UI);
//	Extensions.loadUnpacked: loads an extension (which could open windows or change the foreground through chrome.windows).
var refusedMethods = map[string]bool{
	"Target.exposeDevToolsProtocol": true,
	"PWA.launch":                    true,
	"PWA.launchFilesInApp":          true,
	"PWA.openCurrentPageInApp":      true,
	"PWA.install":                   true,
	"PWA.changeAppUserSettings":     true,
	"FedCm.openUrl":                 true,
	"FedCm.clickDialogButton":       true,
	"Browser.executeBrowserCommand": true,
	"Extensions.loadUnpacked":       true,
}

const (
	// ProxyIDBase is where the ids of the proxy's own CDP messages start; upstream ids of forwarded client commands count from 1 and never reach this range.
	ProxyIDBase  = 1_000_000_000
	inspectLimit = 1 << 20 // large upstream messages (screenshots / screencasts) are not fully parsed; client messages have no such limit and are always fully parsed
)

// Note describes what the proxy did with a message (for logs and counters): Action is rewrite / block / inject.
type Note struct{ Action, Method string }

// Kind returns "action:method".
func (n Note) Kind() string { return n.Action + ":" + n.Method }

// RewriteClientMsg handles a message from a client to Chrome. It returns the message to forward (nil: do not forward) and the response that the
// proxy sends straight back to the client (with the client's original id and sessionId).
//
//	Target.createTarget, Target.openDevTools: not forwarded, error NewTabRefused (an instance is an app window, so a new tab or
//	DevTools would open a separate normal window that is not in a slot and is not auto-restored; only existing tabs may be reused).
//	Page.bringToFront, Target.activateTarget: not forwarded, reported as successful.
//	Commands in refusedMethods (open another window, direct CDP for pages and so on): not forwarded, error WindowCmdRefused.
//	Browser.setWindowBounds: with windowState, left or top not forwarded and reported as successful (it would move the window out of its slot); size-only changes pass.
//	Target.sendMessageToTarget: the inner commands cannot be checked one by one, so it is not forwarded and returns an error (all clients use flatten sessions; nobody needs it).
//
// Blocking must be reliable: client messages of any size are fully parsed as JSON (which also resolves Unicode escapes in "method");
// messages that cannot be parsed are not let through and get an error.
func RewriteClientMsg(msg []byte) (out, reply []byte, note *Note) {
	var m map[string]json.RawMessage
	if json.Unmarshal(msg, &m) != nil {
		return nil, []byte(`{"error":{"code":-32700,"message":"Message must be a valid JSON object"}}`), &Note{"block", "(invalid message)"}
	}
	var method string
	_ = json.Unmarshal(m["method"], &method)
	ok := func() []byte {
		r := map[string]json.RawMessage{"id": m["id"], "result": json.RawMessage(`{}`)}
		if s, has := m["sessionId"]; has {
			r["sessionId"] = s
		}
		return marshal(r)
	}
	if refusedMethods[method] {
		return nil, errorReply(m, -32000, WindowCmdRefused.String()), &Note{"block", method}
	}
	switch method {
	case "Target.sendMessageToTarget":
		return nil, errorReply(m, -32601, "'Target.sendMessageToTarget' wasn't found"), &Note{"block", method}
	case "Page.bringToFront", "Target.activateTarget":
		return nil, ok(), &Note{"block", method}
	case "Target.createTarget", "Target.openDevTools":
		return nil, errorReply(m, -32000, NewTabRefused.String()), &Note{"block", method}
	case "Browser.setWindowBounds":
		var p struct {
			Bounds map[string]json.RawMessage `json:"bounds"`
		}
		_ = json.Unmarshal(m["params"], &p)
		for _, k := range []string{"windowState", "left", "top"} {
			if _, has := p.Bounds[k]; has {
				return nil, ok(), &Note{"block", method}
			}
		}
	}
	return msg, nil, nil
}

// errorReply builds an error response sent by the proxy straight to the client (with the client's original id, or without one if it is not valid).
// Like Chrome, it returns the original sessionId; otherwise Playwright hands the response to the root session, finds no callback and crashes on an assertion.
func errorReply(m map[string]json.RawMessage, code int, message string) []byte {
	r := map[string]any{"error": map[string]any{"code": code, "message": message}}
	if id, has := m["id"]; has {
		var n int64
		if json.Unmarshal(id, &n) == nil {
			r["id"] = id
		}
	}
	if s, has := m["sessionId"]; has {
		var sid string
		if json.Unmarshal(s, &sid) == nil && sid != "" {
			r["sessionId"] = sid
		}
	}
	return marshal(r)
}

// commandMsg builds a CDP command (field order: id, method, params, sessionId).
func commandMsg(id int64, session, method string, params any) []byte {
	var b bytes.Buffer
	b.WriteString(`{"id":`)
	b.WriteString(strconv.FormatInt(id, 10))
	b.WriteString(`,"method":`)
	b.Write(marshal(method))
	if params == nil {
		params = struct{}{}
	}
	b.WriteString(`,"params":`)
	b.Write(marshal(params))
	if session != "" {
		b.WriteString(`,"sessionId":`)
		b.Write(marshal(session))
	}
	b.WriteByte('}')
	return b.Bytes()
}

// marshal serializes without escaping HTML characters (<, > and & stay as they are) and drops the trailing newline.
func marshal(v any) []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return []byte("null")
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}

// ---------- upstream message envelope ----------
// Chrome serializes responses as {"id":N,...} and events as {"method":"X",...}; session messages get ,"sessionId":"S"} appended at the end.
// Messages in this format take the fast path (messages of tens of MB, such as screenshots / screencasts, are not parsed as JSON); others are fully parsed.

var (
	idPrefix     = []byte(`{"id":`)
	methodPrefix = []byte(`{"method":"`)
	sessionKey   = []byte(`,"sessionId":"`)
)

// envelope is the routing information of an upstream message.
type envelope struct {
	isResp  bool
	id      int64
	method  string
	session string
}

// leadingID parses the prefix {"id":N and returns the id and the position after the number.
func leadingID(msg []byte) (int64, int, bool) {
	rest, ok := bytes.CutPrefix(msg, idPrefix)
	if !ok {
		return 0, 0, false
	}
	i := 0
	for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
		i++
	}
	if i == 0 || i >= len(rest) || (rest[i] != ',' && rest[i] != '}') {
		return 0, 0, false
	}
	id, err := strconv.ParseInt(string(rest[:i]), 10, 64)
	return id, len(idPrefix) + i, err == nil
}

// trailingSession finds a trailing ,"sessionId":"S"} and returns S and where that part starts; start is -1 if there is none.
func trailingSession(msg []byte) (string, int) {
	if !bytes.HasSuffix(msg, []byte(`"}`)) {
		return "", -1
	}
	from := max(0, len(msg)-256)
	i := bytes.LastIndex(msg[from:], sessionKey)
	if i < 0 {
		return "", -1
	}
	i += from
	s := msg[i+len(sessionKey) : len(msg)-2]
	if len(s) == 0 || bytes.ContainsAny(s, `"\`) {
		return "", -1
	}
	return string(s), i
}

// parseEnvelope gets the routing information: the fast path first, full parsing if the format differs (a large message in another format counts as having no session).
func parseEnvelope(msg []byte) (envelope, bool) {
	var e envelope
	if id, _, ok := leadingID(msg); ok {
		e.isResp, e.id = true, id
		e.session, _ = trailingSession(msg)
		return e, true
	}
	if rest, ok := bytes.CutPrefix(msg, methodPrefix); ok {
		if j := bytes.IndexByte(rest, '"'); j > 0 && !bytes.ContainsRune(rest[:j], '\\') {
			e.method = string(rest[:j])
			if s, at := trailingSession(msg); at >= 0 {
				e.session = s
				return e, true
			}
			if len(msg) > inspectLimit {
				return e, true
			}
		}
	}
	var m struct {
		ID        *int64 `json:"id"`
		Method    string `json:"method"`
		SessionID string `json:"sessionId"`
	}
	if json.Unmarshal(msg, &m) != nil {
		return e, false
	}
	e = envelope{method: m.Method, session: m.SessionID}
	if m.ID != nil {
		e.isResp, e.id = true, *m.ID
	}
	return e, true
}

// rewriteResponse puts the client's original id back into an upstream response. If strip is not empty and equals the sessionId of the message,
// the sessionId is removed (from the client's point of view its root session has no sessionId).
func rewriteResponse(msg []byte, clientID json.RawMessage, strip string) []byte {
	if _, end, ok := leadingID(msg); ok {
		body := msg[end:]
		if strip != "" {
			if s, at := trailingSession(msg); at >= 0 && s == strip {
				body = msg[end:at]
				out := make([]byte, 0, len(idPrefix)+len(clientID)+len(body)+1)
				out = append(append(append(out, idPrefix...), clientID...), body...)
				return append(out, '}')
			}
		}
		out := make([]byte, 0, len(idPrefix)+len(clientID)+len(body))
		return append(append(append(out, idPrefix...), clientID...), body...)
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(msg, &m) != nil {
		return msg
	}
	m["id"] = clientID
	stripSessionField(m, strip)
	return marshal(m)
}

// stripSession removes the trailing sessionId of an event if it equals strip.
func stripSession(msg []byte, strip string) []byte {
	if s, at := trailingSession(msg); at >= 0 {
		if s != strip {
			return msg
		}
		out := make([]byte, 0, at+1)
		return append(append(out, msg[:at]...), '}')
	}
	if len(msg) > inspectLimit {
		return msg
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(msg, &m) != nil {
		return msg
	}
	if !stripSessionField(m, strip) {
		return msg
	}
	return marshal(m)
}

func stripSessionField(m map[string]json.RawMessage, strip string) bool {
	var s string
	if raw, has := m["sessionId"]; has && json.Unmarshal(raw, &s) == nil && s == strip && strip != "" {
		delete(m, "sessionId")
		return true
	}
	return false
}

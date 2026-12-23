package cdpproxy

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestRewriteClientMsg(t *testing.T) {
	for _, method := range []string{"Target.createTarget", "Target.openDevTools"} {
		out, reply, n := RewriteClientMsg([]byte(`{"id":7,"method":"` + method + `","params":{"url":"about:blank"},"sessionId":"S"}`))
		var r struct {
			ID        int    `json:"id"`
			SessionID string `json:"sessionId"`
			Error     struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		json.Unmarshal(reply, &r)
		if out != nil || n == nil || n.Kind() != "block:"+method || r.ID != 7 || r.SessionID != "S" || r.Error.Message != NewTabRefused.String() ||
			!strings.Contains(r.Error.Message, "instances only allow reusing existing tabs") {
			t.Errorf("%s should be refused with a clear error: %s %s %v", method, out, reply, n)
		}
	}
	for _, method := range []string{"Page.bringToFront", "Target.activateTarget"} {
		out, reply, n := RewriteClientMsg([]byte(`{"id":9,"method":"` + method + `","params":{"targetId":"T"},"sessionId":"S1"}`))
		if out != nil || n.Kind() != "block:"+method || string(reply) != `{"id":9,"result":{},"sessionId":"S1"}` {
			t.Errorf("%s should be blocked and reported as successful: %s %s", method, out, reply)
		}
	}
	out, reply, _ := RewriteClientMsg([]byte(`{"id":3,"method":"Browser.setWindowBounds","params":{"windowId":1,"bounds":{"windowState":"minimized"}}}`))
	if out != nil || string(reply) != `{"id":3,"result":{}}` {
		t.Errorf("should be dropped with windowState: %s %s", out, reply)
	}
	msg := []byte(`{"id":4,"method":"Browser.setWindowBounds","params":{"windowId":1,"bounds":{"width":800,"height":900}}}`)
	if out, reply, n := RewriteClientMsg(msg); !bytes.Equal(out, msg) || reply != nil || n != nil {
		t.Error("size-only changes should pass unchanged")
	}
	msg = []byte(`{"id":5,"method":"Runtime.evaluate","params":{"expression":"1"}}`)
	if out, _, n := RewriteClientMsg(msg); !bytes.Equal(out, msg) || n != nil {
		t.Error("other commands should be forwarded unchanged")
	}
}

func TestCommandMsg(t *testing.T) {
	if got := string(commandMsg(1000000001, "S", "Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true})); got != `{"id":1000000001,"method":"Emulation.setFocusEmulationEnabled","params":{"enabled":true},"sessionId":"S"}` {
		t.Error(got)
	}
	if got := string(commandMsg(1000000002, "", "Browser.getVersion", nil)); got != `{"id":1000000002,"method":"Browser.getVersion","params":{}}` {
		t.Error(got)
	}
}

func TestEnvelope(t *testing.T) {
	cases := []struct {
		msg  string
		want envelope
	}{
		{`{"id":12,"result":{}}`, envelope{isResp: true, id: 12}},
		{`{"id":12,"result":{"a":"}"},"sessionId":"ABC"}`, envelope{isResp: true, id: 12, session: "ABC"}},
		{`{"method":"Page.loadEventFired","params":{"timestamp":1},"sessionId":"S1"}`, envelope{method: "Page.loadEventFired", session: "S1"}},
		{`{"method":"Target.detachedFromTarget","params":{"sessionId":"X"}}`, envelope{method: "Target.detachedFromTarget"}},
		{`{"method":"Target.detachedFromTarget","params":{"targetId":"T","sessionId":"X"}}`, envelope{method: "Target.detachedFromTarget"}},
		// not in the fast path format: full parsing
		{`{"sessionId":"S2","method":"A.b","params":{}}`, envelope{method: "A.b", session: "S2"}},
		{` {"result":{},"id":3}`, envelope{isResp: true, id: 3}},
	}
	for _, c := range cases {
		e, ok := parseEnvelope([]byte(c.msg))
		if !ok || e != c.want {
			t.Errorf("%s -> %+v, want %+v", c.msg, e, c.want)
		}
	}
	if _, ok := parseEnvelope([]byte(`not json`)); ok {
		t.Error("an invalid message should return false")
	}
	// the id and session of a large message (screenshot) are found without full parsing
	big := `{"id":5,"result":{"data":"` + strings.Repeat("A", 3<<20) + `"},"sessionId":"P"}`
	if e, _ := parseEnvelope([]byte(big)); !e.isResp || e.id != 5 || e.session != "P" {
		t.Errorf("large response: %+v", e)
	}
	bigEv := `{"method":"Page.screencastFrame","params":{"data":"` + strings.Repeat("A", 3<<20) + `","sessionId":7},"sessionId":"P"}`
	if e, _ := parseEnvelope([]byte(bigEv)); e.method != "Page.screencastFrame" || e.session != "P" {
		t.Errorf("large event: %+v", e)
	}
}

func TestRewriteResponse(t *testing.T) {
	cases := []struct{ in, id, strip, want string }{
		{`{"id":1000,"result":{}}`, "7", "", `{"id":7,"result":{}}`},
		{`{"id":1000,"result":{},"sessionId":"B"}`, "7", "B", `{"id":7,"result":{}}`},
		{`{"id":1000,"result":{},"sessionId":"C"}`, "7", "B", `{"id":7,"result":{},"sessionId":"C"}`},
		{`{"id":3,"error":{"code":-32601,"message":"x"},"sessionId":"B"}`, "123456789012", "B", `{"id":123456789012,"error":{"code":-32601,"message":"x"}}`},
		// falls back to full parsing
		{`{"result":{},"sessionId":"B","id":3}`, "9", "B", `{"id":9,"result":{}}`},
	}
	for _, c := range cases {
		if got := string(rewriteResponse([]byte(c.in), json.RawMessage(c.id), c.strip)); got != c.want {
			t.Errorf("%s -> %s, want %s", c.in, got, c.want)
		}
	}
	if got := string(stripSession([]byte(`{"method":"A.b","params":{},"sessionId":"B"}`), "B")); got != `{"method":"A.b","params":{}}` {
		t.Error(got)
	}
	if got := string(stripSession([]byte(`{"method":"A.b","params":{},"sessionId":"C"}`), "B")); got != `{"method":"A.b","params":{},"sessionId":"C"}` {
		t.Error(got)
	}
	if got := string(stripSession([]byte(`{"sessionId":"B","method":"A.b"}`), "B")); got != `{"method":"A.b"}` {
		t.Error(got)
	}
}

func TestListAndVersionJSON(t *testing.T) {
	e := ListEntry(TargetInfo{TargetID: "T1", Type: "page", Title: "t", URL: "about:blank"}, "127.0.0.1:9540", "@abc")
	if e["webSocketDebuggerUrl"] != "ws://127.0.0.1:9540/devtools/page/T1" || e["id"] != "T1" ||
		e["devtoolsFrontendUrl"] != "https://chrome-devtools-frontend.appspot.com/serve_rev/@abc/inspector.html?ws=127.0.0.1:9540/devtools/page/T1" {
		t.Error(e)
	}
	var v map[string]string
	json.Unmarshal(VersionJSON(BrowserVersionInfo{ProtocolVersion: "1.3", Product: "Chrome/140.0.1.2", Revision: "@abc", UserAgent: "UA", JSVersion: "14.0"}), &v)
	if v["Browser"] != "Chrome/140.0.1.2" || v["Protocol-Version"] != "1.3" || v["WebKit-Version"] != "537.36 (@abc)" || v["V8-Version"] != "14.0" || v["User-Agent"] != "UA" {
		t.Error(v)
	}
}

// Ways around the check: a method with Unicode escapes, messages over 1 MB, commands nested in sendMessageToTarget and invalid JSON must not let activating commands through.
func TestRewriteClientMsgNoBypass(t *testing.T) {
	// "bringToFront" written with a \u escape must still be recognized and blocked
	out, reply, n := RewriteClientMsg([]byte(`{"id":1,"method":"Page.\u0062ringToFront"}`))
	if out != nil || n == nil || n.Kind() != "block:Page.bringToFront" || string(reply) != `{"id":1,"result":{}}` {
		t.Errorf("a method with Unicode escapes should be blocked: %s %s %v", out, reply, n)
	}
	// messages over 1 MB are checked too
	big := `{"id":2,"method":"Page.bringToFront","params":{"pad":"` + strings.Repeat("A", inspectLimit+10) + `"}}`
	if out, reply, n := RewriteClientMsg([]byte(big)); out != nil || reply == nil || n == nil || n.Kind() != "block:Page.bringToFront" {
		t.Errorf("a very large message should be blocked: %v %v", reply, n)
	}
	// very large normal commands still pass unchanged (a big evaluate must not be hit)
	okBig := []byte(`{"id":3,"method":"Runtime.evaluate","params":{"expression":"` + strings.Repeat("A", inspectLimit+10) + `"}}`)
	if out, _, n := RewriteClientMsg(okBig); !bytes.Equal(out, okBig) || n != nil {
		t.Error("a very large normal command should pass")
	}
	// nested commands cannot be checked one by one: refuse them
	out, reply, n = RewriteClientMsg([]byte(`{"id":4,"method":"Target.sendMessageToTarget","params":{"sessionId":"S","message":"{\"id\":1,\"method\":\"Page.bringToFront\"}"}}`))
	if out != nil || n == nil || n.Kind() != "block:Target.sendMessageToTarget" || !bytes.Contains(reply, []byte(`"id":4`)) || !bytes.Contains(reply, []byte(`"error"`)) {
		t.Errorf("sendMessageToTarget should be refused: %s %s", out, reply)
	}
	// a refusal on a child session must return the sessionId (Playwright dispatches responses by sessionId and crashes on an assertion without it)
	_, reply, _ = RewriteClientMsg([]byte(`{"id":7,"method":"Target.sendMessageToTarget","sessionId":"S1","params":{}}`))
	if !bytes.Contains(reply, []byte(`"sessionId":"S1"`)) || !bytes.Contains(reply, []byte(`"id":7`)) {
		t.Errorf("an error response on a child session should have the sessionId: %s", reply)
	}
	// invalid JSON: refused, not let through
	for _, bad := range []string{`not json`, `{"id":5,"method":"Page.bringToFront"`, `[1]`} {
		out, reply, n := RewriteClientMsg([]byte(bad))
		if out != nil || reply == nil || n == nil || !bytes.Contains(reply, []byte(`"error"`)) {
			t.Errorf("%s should be refused: %s %s %v", bad, out, reply, n)
		}
	}
}

// Commands that can open or activate windows or bypass the proxy to use CDP directly are all blocked: exposeDevToolsProtocol gives pages a direct channel for any
// command (including createTarget / bringToFront), PWA commands open app windows, FedCm opens a URL / sign-in popup, executeBrowserCommand runs browser UI
// commands. None is forwarded; all return an error.
func TestRewriteClientMsgBlocksWindowOpeners(t *testing.T) {
	for _, method := range []string{
		"Target.exposeDevToolsProtocol",
		"PWA.launch", "PWA.launchFilesInApp", "PWA.openCurrentPageInApp", "PWA.install", "PWA.changeAppUserSettings",
		"FedCm.openUrl", "FedCm.clickDialogButton",
		"Browser.executeBrowserCommand",
		"Extensions.loadUnpacked",
	} {
		out, reply, n := RewriteClientMsg([]byte(`{"id":11,"method":"` + method + `","params":{},"sessionId":"S"}`))
		if out != nil || n == nil || n.Kind() != "block:"+method || !bytes.Contains(reply, []byte(`"error"`)) ||
			!bytes.Contains(reply, []byte(`"id":11`)) || !bytes.Contains(reply, []byte(`"sessionId":"S"`)) {
			t.Errorf("%s should be blocked with an error: out=%s reply=%s note=%v", method, out, reply, n)
		}
	}
}

// Browser.setWindowBounds with left / top would move the window out of its slot: like windowState, it is not forwarded and reported as successful; size-only changes still pass.
func TestRewriteClientMsgSetWindowBoundsPosition(t *testing.T) {
	for _, bounds := range []string{`{"left":0,"top":0}`, `{"left":100}`, `{"top":50,"width":800,"height":900}`} {
		out, reply, n := RewriteClientMsg([]byte(`{"id":6,"method":"Browser.setWindowBounds","params":{"windowId":1,"bounds":` + bounds + `}}`))
		if out != nil || n == nil || n.Kind() != "block:Browser.setWindowBounds" || string(reply) != `{"id":6,"result":{}}` {
			t.Errorf("bounds %s should be blocked and reported as successful: out=%s reply=%s note=%v", bounds, out, reply, n)
		}
	}
}

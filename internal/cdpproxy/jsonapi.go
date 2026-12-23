package cdpproxy

// HTTP /json/*: implemented entirely by the proxy with CDP commands, in the same output format as Chrome's own DevTools HTTP interface
// (keys in alphabetical order, 3-space indentation).
//   /json/version            built from Browser.getVersion; webSocketDebuggerUrl points to the proxy
//   /json, /json/list        Target.getTargets (without browser / tab / dedicated workers, like Chrome)
//   /json/new?<url>          refused (403, NewTabRefused): instances only allow reusing existing tabs
//   /json/close/<id>         Target.closeTarget
//   /json/activate/<id>      reports success, does nothing
// /json/protocol is not available over CDP and returns 404.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
)

// TargetInfo is one entry of Target.getTargets / getTargetInfo.
type TargetInfo struct {
	TargetID string `json:"targetId"`
	Type     string `json:"type"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	Attached bool   `json:"attached"`
}

// hiddenTypes are the target types that Chrome's /json/list does not show.
var hiddenTypes = map[string]bool{"browser": true, "tab": true, "worker": true}

// ListEntry converts a target to an entry of /json/list (host is the proxy address, revision the revision from Browser.getVersion).
func ListEntry(t TargetInfo, host, revision string) map[string]string {
	ws := host + "/devtools/page/" + t.TargetID
	return map[string]string{
		"description":          "",
		"devtoolsFrontendUrl":  fmt.Sprintf("https://chrome-devtools-frontend.appspot.com/serve_rev/%s/inspector.html?ws=%s", revision, ws),
		"id":                   t.TargetID,
		"title":                t.Title,
		"type":                 t.Type,
		"url":                  t.URL,
		"webSocketDebuggerUrl": "ws://" + ws,
	}
}

// BrowserVersionInfo is the result of Browser.getVersion.
type BrowserVersionInfo struct {
	ProtocolVersion string `json:"protocolVersion"`
	Product         string `json:"product"`
	Revision        string `json:"revision"`
	UserAgent       string `json:"userAgent"`
	JSVersion       string `json:"jsVersion"`
}

// VersionJSON builds the content in the format of Chrome's /json/version (without webSocketDebuggerUrl).
func VersionJSON(v BrowserVersionInfo) []byte {
	b, _ := json.Marshal(map[string]string{
		"Browser":          v.Product,
		"Protocol-Version": v.ProtocolVersion,
		"User-Agent":       v.UserAgent,
		"V8-Version":       v.JSVersion,
		"WebKit-Version":   "537.36 (" + v.Revision + ")",
	})
	return b
}

func indent(v any) []byte {
	b, _ := json.MarshalIndent(v, "", "   ")
	return b
}

func (p *Proxy) publicHost(req *http.Request) string {
	if req.Host != "" {
		return req.Host
	}
	return p.Addr()
}

// versionBase returns the content of /json/version (without addresses), fetched once with Browser.getVersion and then cached.
func (p *Proxy) versionBase() ([]byte, string, error) {
	p.mu.Lock()
	v := p.version
	p.mu.Unlock()
	if v == nil {
		var info BrowserVersionInfo
		if err := p.Session().Call("Browser.getVersion", nil, &info); err != nil {
			return nil, "", err
		}
		v = VersionJSON(info)
		p.mu.Lock()
		p.version = v
		p.mu.Unlock()
	}
	var m map[string]any
	if err := json.Unmarshal(v, &m); err != nil {
		return nil, "", err
	}
	rev := "@unknown"
	if w, _ := m["WebKit-Version"].(string); strings.HasPrefix(w, "537.36 (") {
		rev = strings.TrimSuffix(strings.TrimPrefix(w, "537.36 ("), ")")
	}
	return v, rev, nil
}

func (p *Proxy) serveHTTP(c net.Conn, req *http.Request) {
	path := strings.TrimSuffix(req.URL.Path, "/")
	host := p.publicHost(req)
	fail := func(status int, err error) { respond(c, status, "text/plain; charset=UTF-8", []byte(err.Error())) }
	const jsonType = "application/json; charset=UTF-8"
	switch {
	case path == "/json/version":
		v, _, err := p.versionBase()
		if err != nil {
			fail(502, err)
			return
		}
		var m map[string]any
		json.Unmarshal(v, &m)
		m["webSocketDebuggerUrl"] = "ws://" + host + p.path("/devtools/browser/"+p.browserID)
		respond(c, 200, jsonType, indent(m))
	case path == "/json" || path == "/json/list":
		_, rev, err := p.versionBase()
		if err != nil {
			fail(502, err)
			return
		}
		var r struct {
			TargetInfos []TargetInfo `json:"targetInfos"`
		}
		if err := p.Session().Call("Target.getTargets", nil, &r); err != nil {
			fail(502, err)
			return
		}
		list := []map[string]string{}
		for _, t := range r.TargetInfos {
			if !hiddenTypes[t.Type] {
				list = append(list, p.listEntry(t, host, rev))
			}
		}
		respond(c, 200, jsonType, indent(list))
	case path == "/json/new":
		p.note(Note{"block", "/json/new"})
		respond(c, 403, "text/plain; charset=UTF-8", []byte(NewTabRefused.String()))
	case strings.HasPrefix(path, "/json/close/"):
		id := strings.TrimPrefix(path, "/json/close/")
		if err := p.Session().Call("Target.closeTarget", map[string]any{"targetId": id}, nil); err != nil {
			respond(c, 404, "text/plain; charset=UTF-8", []byte("No such target id: "+id))
			return
		}
		respond(c, 200, "text/plain; charset=UTF-8", []byte("Target is closing"))
	case strings.HasPrefix(path, "/json/activate/"):
		p.note(Note{"block", "/json/activate"})
		respond(c, 200, "text/plain; charset=UTF-8", []byte("Target activated"))
	default:
		respond(c, 404, "text/plain; charset=UTF-8", bytes.TrimSpace([]byte("Unknown command: "+strings.TrimPrefix(path, "/json/"))))
	}
}

package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Web pages in a browser can send requests to a loopback address: those with Origin, those using a domain name (DNS rebinding) and GETs to
// state-changing routes (<img> and the like) must all be refused.
func TestRejectsBrowserRequests(t *testing.T) {
	s := NewServer()
	calls := 0
	h := func([]byte) (any, error) { calls++; return map[string]bool{"ok": true}, nil }
	s.Handle("/quit", h)
	s.Handle("/status", h)
	for _, c := range []struct {
		name, method, path, host, origin string
		want                             int
	}{
		{"local POST", "POST", "/quit", "127.0.0.1:9530", "", 200},
		{"localhost", "POST", "/quit", "localhost:9530", "", 200},
		{"IPv6 loopback", "POST", "/quit", "[::1]:9530", "", 200},
		{"read-only GET", "GET", "/status", "127.0.0.1:9530", "", 200},
		{"cross-site POST from a page", "POST", "/quit", "127.0.0.1:9530", "https://evil.example", 403},
		{"POST from a sandboxed page", "POST", "/quit", "127.0.0.1:9530", "null", 403},
		{"DNS rebinding", "POST", "/quit", "evil.example:9530", "", 403},
		{"DNS rebinding read", "GET", "/status", "evil.example:9530", "", 403},
		{"state-changing GET", "GET", "/quit?force=true", "127.0.0.1:9530", "", 405},
	} {
		calls = 0
		r := httptest.NewRequest(c.method, "http://"+c.host+c.path, strings.NewReader("{}"))
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		w := httptest.NewRecorder()
		s.mux.ServeHTTP(w, r)
		if w.Code != c.want || (calls == 1) != (c.want == http.StatusOK) {
			t.Errorf("%s: HTTP %d (want %d), handler called %d times", c.name, w.Code, c.want, calls)
		}
	}
}

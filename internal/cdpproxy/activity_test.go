package cdpproxy

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestCredentialSurvivesOnlyItsInstance(t *testing.T) {
	start := func(addr, token string) *Proxy {
		p, err := Start(Options{Listen: addr, Token: token, Up: newFakeChrome(t)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { p.Close() })
		return p
	}
	p := start("127.0.0.1:0", "first")
	addr := p.Addr()
	get := func(path string, want int) []byte {
		t.Helper()
		r, err := http.Get("http://" + addr + path)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		if r.StatusCode != want {
			t.Fatalf("%s: %d %s", path, r.StatusCode, b)
		}
		return b
	}
	get("/json/version", 403)
	var v map[string]string
	json.Unmarshal(get("/first/json/version", 200), &v)
	if !strings.Contains(v["webSocketDebuggerUrl"], "/first/devtools/browser/") {
		t.Fatal(v)
	}
	if !strings.Contains(string(get("/first/json/list", 200)), "/first/devtools/page/") {
		t.Fatal("page addresses must contain the token")
	}
	p.Close()
	start(addr, "second")
	get("/first/json/version", 403)
	get("/second/json/version", 200)
}

func TestIdleRetirement(t *testing.T) {
	p := startTest(t).Proxy
	old := time.Now().Add(-2 * time.Hour)
	age := func() { p.mu.Lock(); p.lastRequest = old; p.mu.Unlock() }
	age()
	// Internal periodic checks do not count as activity.
	if err := p.Session().Call("Target.getTargets", nil, nil); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	unchanged := p.lastRequest.Equal(old)
	p.mu.Unlock()
	if !unchanged {
		t.Fatal("internal sampling must not refresh external activity")
	}
	finish, err := p.BeginUse()
	if err != nil {
		t.Fatal(err)
	}
	age()
	if p.RetireIfIdle(time.Now().Add(-30 * time.Minute)) {
		t.Fatal("must not be cleaned up while an operation is running")
	}
	finish()
	if p.RetireIfIdle(time.Now().Add(-30 * time.Minute)) {
		t.Fatal("the timer should restart when the operation ends")
	}
	age()
	p.mu.Lock()
	p.pending[123] = pend{}
	p.mu.Unlock()
	if p.RetireIfIdle(time.Now().Add(-30 * time.Minute)) {
		t.Fatal("must not be cleaned up while waiting for a CDP result")
	}
	p.mu.Lock()
	delete(p.pending, 123)
	p.mu.Unlock()
	if !p.RetireIfIdle(time.Now().Add(-30 * time.Minute)) {
		t.Fatal("should be allowed to close once idle long enough")
	}
	if _, err := p.BeginUse(); err == nil {
		t.Fatal("must not accept operations after being cleared to close")
	}
	p.CancelRetire()
	finish, err = p.BeginUse()
	if err != nil {
		t.Fatal(err)
	}
	finish()
}

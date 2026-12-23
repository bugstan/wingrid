package cdpproxy

import (
	"bufio"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

type testProxy struct {
	*Proxy
	f     *fakeChrome
	port  int
	nmu   sync.Mutex
	notes []string
}

func startTest(t *testing.T) *testProxy {
	f := newFakeChrome(t)
	tp := &testProxy{f: f}
	p, err := Start(Options{Listen: "127.0.0.1:0", Token: "t", Up: f, OnNote: func(n Note) {
		tp.nmu.Lock()
		tp.notes = append(tp.notes, n.Kind())
		tp.nmu.Unlock()
	}})
	if err != nil {
		t.Fatal(err)
	}
	tp.Proxy = p
	tp.port = p.ln.Addr().(*net.TCPAddr).Port
	t.Cleanup(func() { p.Close() })
	return tp
}

func (tp *testProxy) takeNotes() []string {
	tp.nmu.Lock()
	defer tp.nmu.Unlock()
	n := tp.notes
	tp.notes = nil
	return n
}

func (tp *testProxy) get(t *testing.T, path string) (int, string) {
	r, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/t%s", tp.port, path))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return r.StatusCode, string(b)
}

func (tp *testProxy) dial(t *testing.T, path string) *wsConn {
	ws, err := dialWS(tp.port, "/t"+path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.c.Close() })
	return ws
}

func readJSON(t *testing.T, w *wsConn) map[string]any {
	t.Helper()
	w.c.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, msg, err := w.readMessage()
	if err != nil {
		t.Fatalf("reading a client message: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(msg, &m); err != nil {
		t.Fatalf("client received invalid JSON: %.100s", msg)
	}
	m["_raw"] = string(msg)
	return m
}

// expectClosed asserts that the client connection is closed soon (instead of hanging).
func expectClosed(t *testing.T, w *wsConn, what string) {
	t.Helper()
	w.c.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		op, _, err := w.readMessage()
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				t.Errorf("%s: the client hangs", what)
			}
			return
		}
		if op == opClose {
			return
		}
	}
}

func send(w *wsConn, s string) { w.write(opText, []byte(s)) }

// Simulates Chrome having accepted the exit command without having answered or exited yet, to check that the proxy does not disconnect early.
type pendingBrowserClose struct {
	*fakeChrome
	requested chan fakeMsg
}

func (f *pendingBrowserClose) Send(b []byte) error {
	var m fakeMsg
	if err := json.Unmarshal(b, &m); err == nil && m.Method == "Browser.close" {
		f.requested <- m
		return nil
	}
	return f.fakeChrome.Send(b)
}

func TestRequestBrowserClosePreservesConnections(t *testing.T) {
	up := &pendingBrowserClose{fakeChrome: newFakeChrome(t), requested: make(chan fakeMsg, 1)}
	p, err := Start(Options{Listen: "127.0.0.1:0", Token: "t", Up: up})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	tp := &testProxy{Proxy: p, f: up.fakeChrome, port: p.ln.Addr().(*net.TCPAddr).Port}
	w := tp.dial(t, "/devtools/browser/"+p.browserID)
	if err := p.RequestBrowserClose(); err != nil {
		t.Fatal(err)
	}
	m := <-up.requested
	if m.SessionID != "" || m.ID < ProxyIDBase {
		t.Fatalf("the exit command did not use the proxy's own root session: %+v", m)
	}
	select {
	case <-p.Done():
		t.Fatal("requesting the exit closed the proxy early")
	default:
	}
	if up.closed() {
		t.Fatal("requesting the exit closed the upstream early")
	}
	send(w, `{"id":17,"method":"Browser.getVersion"}`)
	if reply := readJSON(t, w); reply["id"] != float64(17) || reply["result"] == nil {
		t.Fatalf("the client cannot continue after the exit request: %v", reply)
	}
}

func TestJSONEndpoints(t *testing.T) {
	tp := startTest(t)
	host := fmt.Sprintf("127.0.0.1:%d", tp.port)

	code, body := tp.get(t, "/json/version/")
	var v map[string]string
	json.Unmarshal([]byte(body), &v)
	if code != 200 || v["Browser"] != "Chrome/140.0.1.2" || v["webSocketDebuggerUrl"] != "ws://"+host+"/t/devtools/browser/"+tp.browserID || v["Protocol-Version"] != "1.3" {
		t.Errorf("/json/version: %d %s", code, body)
	}
	// the version is fetched only once
	tp.get(t, "/json/version")
	n := 0
	for _, m := range tp.f.methods() {
		if m == "Browser.getVersion" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("Browser.getVersion should be cached, called %d times", n)
	}

	for _, path := range []string{"/json", "/json/list"} {
		code, body = tp.get(t, path)
		var list []map[string]string
		json.Unmarshal([]byte(body), &list)
		if code != 200 || len(list) != 2 || list[0]["id"] != "T1" || list[1]["type"] != "service_worker" ||
			list[0]["webSocketDebuggerUrl"] != "ws://"+host+"/t/devtools/page/T1" || !strings.Contains(body, "\n   ") {
			t.Errorf("%s (without tab / worker, 3-space indentation): %d %s", path, code, body)
		}
	}

	before := len(tp.f.methods())
	if code, body = tp.get(t, "/json/new?http://localhost:5182/play/x/%3Fa%3D1"); code != 403 || body != NewTabRefused.String() || len(tp.f.methods()) != before {
		t.Errorf("/json/new should be refused without sending any command: %d %s", code, body)
	}

	if code, body = tp.get(t, "/json/close/T1"); code != 200 || body != "Target is closing" {
		t.Errorf("/json/close: %d %s", code, body)
	}
	if code, body = tp.get(t, "/json/close/NOPE"); code != 404 || !strings.Contains(body, "No such target id") {
		t.Errorf("/json/close of a missing target: %d %s", code, body)
	}
	before = len(tp.f.methods())
	if code, body = tp.get(t, "/json/activate/T1"); code != 200 || body != "Target activated" || len(tp.f.methods()) != before {
		t.Errorf("/json/activate should report success without sending any command: %d %s", code, body)
	}
	if code, _ = tp.get(t, "/json/protocol"); code != 404 {
		t.Errorf("/json/protocol: %d", code)
	}
	if got := tp.takeNotes(); strings.Join(got, ",") != "block:/json/new,block:/json/activate" {
		t.Errorf("notes: %v", got)
	}
}

func TestBrowserClientMux(t *testing.T) {
	tp := startTest(t)
	f := tp.f
	a := tp.dial(t, "/devtools/browser/"+tp.browserID)
	b := tp.dial(t, "/devtools/browser/whatever")
	// Both clients use id 1: each gets its own response and does not see the sessionId of the root session
	send(a, `{"id":1,"method":"Test.event","params":{"method":"A.only"}}`)
	send(b, `{"id":1,"method":"Browser.getVersion"}`)
	ra1, ra2 := readJSON(t, a), readJSON(t, a)
	if ra1["method"] != "A.only" || ra1["sessionId"] != nil || ra2["id"] != 1.0 || ra2["sessionId"] != nil {
		t.Errorf("A received: %v / %v", ra1["_raw"], ra2["_raw"])
	}
	rb := readJSON(t, b)
	if rb["id"] != 1.0 || rb["result"].(map[string]any)["product"] != "Chrome/140.0.1.2" || rb["sessionId"] != nil {
		t.Errorf("B received: %v", rb["_raw"])
	}
	// upstream ids are remapped and the root session is added
	f.mu.Lock()
	var upA, upB fakeMsg
	for _, m := range f.got {
		switch {
		case m.Method == "Test.event":
			upA = m
		case m.Method == "Browser.getVersion" && m.ID < ProxyIDBase:
			upB = m
		}
	}
	f.mu.Unlock()
	if upA.ID == upB.ID || upA.SessionID == upB.SessionID || upA.ID >= ProxyIDBase || upA.SessionID == "" || f.target(upA.SessionID) != "browser" {
		t.Errorf("upstream messages should have remapped ids and the browser session of the client: %s", upA.raw)
	}

	// Blocked: the proxy answers itself, the upstream receives nothing
	send(a, `{"id":2,"method":"Page.bringToFront","sessionId":"X"}`)
	if r := readJSON(t, a); r["_raw"] != `{"id":2,"result":{},"sessionId":"X"}` {
		t.Errorf("response to a blocked command: %v", r["_raw"])
	}
	send(a, `{"id":3,"method":"Target.activateTarget","params":{"targetId":"T1"}}`)
	if r := readJSON(t, a); r["_raw"] != `{"id":3,"result":{}}` {
		t.Errorf("response to a blocked command: %v", r["_raw"])
	}
	// Refused: createTarget is not sent upstream and gets a clear error
	before := len(f.methods())
	send(a, `{"id":4,"method":"Target.createTarget","params":{"url":"about:blank","focus":true}}`)
	if r := readJSON(t, a); r["id"] != 4.0 || !strings.Contains(r["_raw"].(string), "instances only allow reusing existing tabs") {
		t.Errorf("createTarget response: %v", r["_raw"])
	}
	for _, m := range f.methods()[before:] {
		if m == "Target.createTarget" {
			t.Error("createTarget must not be sent upstream")
		}
	}

	// Auto-attach: the attach event goes to A (without the root session) and the child session gets focus emulation; B receives nothing
	tp.takeNotes()
	send(a, `{"id":5,"method":"Target.setAutoAttach","params":{"autoAttach":true,"waitForDebuggerOnStart":true,"flatten":true}}`)
	ev := readJSON(t, a)
	child, _ := ev["params"].(map[string]any)["sessionId"].(string)
	if ev["method"] != "Target.attachedToTarget" || ev["sessionId"] != nil || child == "" {
		t.Fatalf("attach event: %v", ev["_raw"])
	}
	inj, ok := f.waitFor("Emulation.setFocusEmulationEnabled", time.Second)
	if !ok || inj.SessionID != child || inj.ID < ProxyIDBase {
		t.Errorf("the child session should get focus emulation (id in the proxy range): %s", inj.raw)
	}
	readJSON(t, a) // T1 is the only page target, so this reads the setAutoAttach response
	// Commands in a child session: the response keeps its sessionId; the response to the injected command is not passed to the client
	send(a, fmt.Sprintf(`{"id":6,"method":"Runtime.evaluate","params":{"expression":"1"},"sessionId":"%s"}`, child))
	for {
		r := readJSON(t, a)
		if r["id"] == 6.0 {
			if r["sessionId"] != child {
				t.Errorf("the child session response should keep its sessionId: %v", r["_raw"])
			}
			break
		}
		if id, _ := r["id"].(float64); id >= ProxyIDBase {
			t.Errorf("responses to the proxy's own commands must not be passed to the client: %v", r["_raw"])
		}
	}
	// Events of the child session only go to A
	send(a, fmt.Sprintf(`{"id":7,"method":"Test.event","params":{"method":"Page.frameNavigated"},"sessionId":"%s"}`, child))
	if r := readJSON(t, a); r["method"] != "Page.frameNavigated" || r["sessionId"] != child {
		t.Errorf("child session event: %v", r["_raw"])
	}
	readJSON(t, a)
	send(b, `{"id":2,"method":"Runtime.evaluate"}`)
	if r := readJSON(t, b); r["id"] != 2.0 {
		t.Errorf("B must not receive events of A: %v", r["_raw"])
	}

	// A large message (20 MB) is forwarded completely
	send(b, `{"id":3,"method":"Test.big","params":{"n":20000000}}`)
	b.c.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, msg, err := b.readMessage(); err != nil || !strings.HasPrefix(string(msg), `{"id":3,"result":{"data":"AAAA`) || len(msg) < 20000000 || strings.Contains(string(msg[len(msg)-50:]), "sessionId") {
		t.Errorf("large message: %d bytes %v", len(msg), err)
	}

	// Invalid message: the proxy returns an error and does not forward it
	send(b, `{"method":"Runtime.evaluate"}`)
	if r := readJSON(t, b); r["error"] == nil {
		t.Errorf("should fail without an id: %v", r["_raw"])
	}

	// A disconnects: the proxy detaches the root session of A and drops the session ownership of A
	rootA := upA.SessionID
	a.write(opClose, []byte{0x03, 0xE8})
	a.c.Close()
	if m, ok := f.waitFor("Target.detachFromTarget", 2*time.Second); !ok || !strings.Contains(string(m.Params), rootA) || m.SessionID != "" {
		t.Errorf("the root session of A should be detached after A disconnects: %s", m.raw)
	}
	time.Sleep(50 * time.Millisecond)
	tp.mu.Lock()
	for s, c := range tp.owners {
		if s == rootA || s == child {
			t.Errorf("session %s of A is still registered to %p", s, c)
		}
	}
	tp.mu.Unlock()
	tp.mu.Lock()
	if n := len(tp.clients); n != 1 {
		t.Errorf("%d clients", n)
	}
	tp.mu.Unlock()
	if got := tp.takeNotes(); len(got) < 1 || got[0] != "inject:Emulation.setFocusEmulationEnabled" {
		t.Errorf("notes: %v", got)
	}
}

func TestPageClient(t *testing.T) {
	tp := startTest(t)
	f := tp.f
	if _, err := dialWS(tp.port, "/t/devtools/page/NOPE"); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("a missing page should give 404: %v", err)
	}
	f.waitFor("Target.attachToTarget", time.Second) // NOPE
	c := tp.dial(t, "/devtools/page/T1")
	att, _ := f.waitFor("Target.attachToTarget", time.Second)
	if !strings.Contains(string(att.Params), `"flatten":true`) || !strings.Contains(string(att.Params), `"T1"`) {
		t.Errorf("should attach with flatten: %s", att.raw)
	}
	inj, _ := f.waitFor("Emulation.setFocusEmulationEnabled", time.Second)
	root := inj.SessionID
	if f.target(root) != "T1" {
		t.Errorf("the page session should get focus emulation on connect: %s", inj.raw)
	}
	// Commands without a sessionId go to the page session and their responses have no sessionId; neither do events of the page session
	send(c, `{"id":1,"method":"Test.event","params":{"method":"Page.loadEventFired"}}`)
	ev, r := readJSON(t, c), readJSON(t, c)
	if ev["method"] != "Page.loadEventFired" || ev["sessionId"] != nil || r["id"] != 1.0 || r["sessionId"] != nil {
		t.Errorf("page level: %v / %v", ev["_raw"], r["_raw"])
	}
	if m, _ := f.waitFor("Test.event", time.Second); m.SessionID != root {
		t.Errorf("the page session should be added: %s", m.raw)
	}
	// Auto-attach on a page-level connection (child sessions such as iframes) keeps the sessionId
	send(c, `{"id":2,"method":"Target.setAutoAttach","params":{"autoAttach":true,"flatten":true}}`)
	if ev := readJSON(t, c); ev["method"] != "Target.attachedToTarget" || ev["sessionId"] != nil {
		t.Errorf("child session attach event: %v", ev["_raw"])
	}
	// The page is closed: the root connection gets a detach event -> the client is disconnected (as on a direct connection)
	d := tp.dial(t, "/devtools/page/T1")
	f.waitFor("Emulation.setFocusEmulationEnabled", time.Second)
	send(d, `{"id":1,"method":"Test.pageClosed","params":{"targetId":"T1"}}`)
	expectClosed(t, c, "after the page closed")
	expectClosed(t, d, "after the page closed")
}

func TestUpstreamDisconnect(t *testing.T) {
	tp := startTest(t)
	a := tp.dial(t, "/devtools/browser/x")
	p := tp.dial(t, "/devtools/page/T1")
	var wg sync.WaitGroup
	callErr := make(chan error, 1)
	wg.Go(func() { callErr <- tp.Session().Call("Test.hang", nil, nil) })
	time.Sleep(50 * time.Millisecond)
	send(a, `{"id":1,"method":"Test.die"}`)
	expectClosed(t, a, "after the upstream disconnected")
	expectClosed(t, p, "after the upstream disconnected")
	wg.Wait()
	select {
	case <-tp.Done():
	case <-time.After(time.Second):
		t.Error("Done should be closed")
	}
	if tp.Err() == nil {
		t.Error("Err should not be nil")
	}
	if code, body := tp.get(t, "/json/version"); code != 502 {
		t.Errorf("HTTP should give 502 after the upstream disconnected: %d %s", code, body)
	}
	if err := tp.Session().Call("Browser.getVersion", nil, nil); err == nil {
		t.Error("Session calls should fail after the upstream disconnected")
	}
}

func TestSessionAndClose(t *testing.T) {
	tp := startTest(t)
	var v BrowserVersionInfo
	if err := tp.Session().Call("Browser.getVersion", nil, &v); err != nil || v.Product != "Chrome/140.0.1.2" {
		t.Errorf("Session: %+v %v", v, err)
	}
	m, _ := tp.f.waitFor("Browser.getVersion", time.Second)
	if m.ID < ProxyIDBase || m.SessionID != "" {
		t.Errorf("the own session should use ids in the proxy range and no session: %s", m.raw)
	}
	if err := tp.Session().Call("Target.attachToTarget", map[string]any{"targetId": "NOPE"}, nil); err == nil || !strings.Contains(err.Error(), "No target") {
		t.Errorf("the error should be returned: %v", err)
	}
	if err := tp.Session().(SessionCaller).CallIn("BAD", "Runtime.evaluate", nil, nil); err == nil {
		t.Error("a missing session should fail")
	}
	a := tp.dial(t, "/devtools/browser/x")
	tp.Close()
	expectClosed(t, a, "after Close")
	if !tp.f.closed() {
		t.Error("Close should close the upstream")
	}
	if _, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", tp.port), time.Second); err == nil {
		t.Error("must not listen after Close")
	}
}

func TestStartRequiresToken(t *testing.T) {
	if p, err := Start(Options{Listen: "127.0.0.1:0", Up: newFakeChrome(t)}); err == nil {
		p.Close()
		t.Fatal("should refuse to start without an instance token")
	}
}

// dialWS opens a WebSocket as a client (127.0.0.1:port + path).
func dialWS(port int, path string) (*wsConn, error) {
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 5*time.Second)
	if err != nil {
		return nil, err
	}
	var k [16]byte
	rand.Read(k[:])
	key := base64.StdEncoding.EncodeToString(k[:])
	fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: 127.0.0.1:%d\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n", path, port, key)
	br := bufio.NewReaderSize(c, 64<<10)
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		c.Close()
		return nil, err
	}
	c.SetReadDeadline(time.Time{})
	if resp.StatusCode != 101 || resp.Header.Get("Sec-WebSocket-Accept") != wsAccept(key) {
		c.Close()
		return nil, fmt.Errorf("WebSocket handshake failed: %s", resp.Status)
	}
	return &wsConn{c: c, r: br, mask: true}, nil
}

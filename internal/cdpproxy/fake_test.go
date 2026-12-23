package cdpproxy

// A fake Chrome (implements Upstream): answers in Chrome's format (session messages get ,"sessionId":"S"} appended) and simulates sessions, auto-attach and the target list.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"testing"
	"time"
)

type fakeMsg struct {
	ID        int64           `json:"id"`
	Method    string          `json:"method"`
	Params    json.RawMessage `json:"params"`
	SessionID string          `json:"sessionId"`
	raw       string
}

type fakeChrome struct {
	t    *testing.T
	out  chan []byte
	done chan struct{}
	once sync.Once

	mu       sync.Mutex
	got      []fakeMsg
	gotCh    chan fakeMsg
	sessions map[string]string // sessionId -> targetId ("browser" for browser sessions)
	targets  []TargetInfo
	n        int
	navErr   bool // Page.navigate returns an error
}

func newFakeChrome(t *testing.T) *fakeChrome {
	return &fakeChrome{t: t, out: make(chan []byte, 1000), done: make(chan struct{}), gotCh: make(chan fakeMsg, 1000),
		sessions: map[string]string{},
		targets: []TargetInfo{
			{TargetID: "T1", Type: "page", Title: "about:blank", URL: "about:blank"},
			{TargetID: "W1", Type: "service_worker", URL: "https://x/sw.js"},
			{TargetID: "TAB", Type: "tab", URL: "about:blank"},
			{TargetID: "DW", Type: "worker", URL: "blob:x"},
		}}
}

// emit sends a message in Chrome's format: session messages get the sessionId appended.
func (f *fakeChrome) emit(body, session string) {
	b := []byte(body)
	if session != "" {
		b = append(b[:len(b)-1], fmt.Sprintf(`,"sessionId":"%s"}`, session)...)
	}
	select {
	case f.out <- b:
	case <-f.done:
	}
}

func (f *fakeChrome) result(m fakeMsg, result string) {
	f.emit(fmt.Sprintf(`{"id":%d,"result":%s}`, m.ID, result), m.SessionID)
}

func (f *fakeChrome) Recv() ([]byte, error) {
	select {
	case b := <-f.out:
		return b, nil
	case <-f.done:
		return nil, io.EOF
	}
}

func (f *fakeChrome) Close() error {
	f.once.Do(func() { close(f.done) })
	return nil
}

func (f *fakeChrome) closed() bool {
	select {
	case <-f.done:
		return true
	default:
		return false
	}
}

func (f *fakeChrome) newSession(target string) string {
	f.n++
	s := fmt.Sprintf("S%d", f.n)
	f.sessions[s] = target
	return s
}

func (f *fakeChrome) info(id string) (TargetInfo, bool) {
	for _, t := range f.targets {
		if t.TargetID == id {
			return t, true
		}
	}
	return TargetInfo{}, false
}

func (f *fakeChrome) Send(b []byte) error {
	if f.closed() {
		return io.ErrClosedPipe
	}
	var m fakeMsg
	if err := json.Unmarshal(b, &m); err != nil {
		f.t.Errorf("upstream received invalid JSON: %s", b)
		return nil
	}
	m.raw = string(b)
	f.mu.Lock()
	f.got = append(f.got, m)
	f.mu.Unlock()
	f.gotCh <- m
	var p struct {
		TargetID  string `json:"targetId"`
		SessionID string `json:"sessionId"`
		N         int    `json:"n"`
		Method    string `json:"method"`
		Params    json.RawMessage
	}
	json.Unmarshal(m.Params, &p)
	f.mu.Lock()
	defer f.mu.Unlock()
	if m.SessionID != "" && f.sessions[m.SessionID] == "" {
		f.emit(fmt.Sprintf(`{"id":%d,"error":{"code":-32001,"message":"Session with given id not found."}}`, m.ID), "")
		return nil
	}
	switch m.Method {
	case "Browser.getVersion":
		f.result(m, `{"protocolVersion":"1.3","product":"Chrome/140.0.1.2","revision":"@abc123","userAgent":"UA","jsVersion":"14.0"}`)
	case "Target.attachToBrowserTarget":
		s := f.newSession("browser")
		f.emit(fmt.Sprintf(`{"method":"Target.attachedToTarget","params":{"sessionId":"%s","targetInfo":{"targetId":"B","type":"browser"},"waitingForDebugger":false}}`, s), m.SessionID)
		f.result(m, fmt.Sprintf(`{"sessionId":"%s"}`, s))
	case "Target.attachToTarget":
		t, ok := f.info(p.TargetID)
		if !ok {
			f.emit(fmt.Sprintf(`{"id":%d,"error":{"code":-32602,"message":"No target with given id found"}}`, m.ID), m.SessionID)
			return nil
		}
		s := f.newSession(t.TargetID)
		f.emit(fmt.Sprintf(`{"method":"Target.attachedToTarget","params":{"sessionId":"%s","targetInfo":{"targetId":"%s","type":"%s"},"waitingForDebugger":false}}`, s, t.TargetID, t.Type), m.SessionID)
		f.result(m, fmt.Sprintf(`{"sessionId":"%s"}`, s))
	case "Target.setAutoAttach":
		for _, t := range f.targets {
			if t.Type == "page" {
				s := f.newSession(t.TargetID)
				f.emit(fmt.Sprintf(`{"method":"Target.attachedToTarget","params":{"sessionId":"%s","targetInfo":{"targetId":"%s","type":"page"},"waitingForDebugger":true}}`, s, t.TargetID), m.SessionID)
			}
		}
		f.result(m, `{}`)
	case "Target.detachFromTarget":
		delete(f.sessions, p.SessionID)
		f.emit(fmt.Sprintf(`{"method":"Target.detachedFromTarget","params":{"sessionId":"%s"}}`, p.SessionID), m.SessionID)
		f.result(m, `{}`)
	case "Target.getTargets":
		b, _ := json.Marshal(map[string]any{"targetInfos": f.targets})
		f.result(m, string(b))
	case "Target.getTargetInfo":
		t, _ := f.info(p.TargetID)
		b, _ := json.Marshal(map[string]any{"targetInfo": t})
		f.result(m, string(b))
	case "Target.closeTarget":
		if _, ok := f.info(p.TargetID); !ok {
			f.emit(fmt.Sprintf(`{"id":%d,"error":{"code":-32602,"message":"No target with given id found"}}`, m.ID), m.SessionID)
			return nil
		}
		f.result(m, `{"success":true}`)
	case "Test.big": // large response
		f.result(m, fmt.Sprintf(`{"data":"%s"}`, bytes.Repeat([]byte("A"), p.N)))
	case "Test.event": // send an event on the caller's session
		f.emit(fmt.Sprintf(`{"method":"%s","params":{"x":1}}`, p.Method), m.SessionID)
		f.result(m, `{}`)
	case "Test.pageClosed": // page closed: the root connection is told that this session was detached
		for s, t := range f.sessions {
			if t == p.TargetID {
				delete(f.sessions, s)
				f.emit(fmt.Sprintf(`{"method":"Target.detachedFromTarget","params":{"sessionId":"%s","targetId":"%s"}}`, s, t), "")
			}
		}
		f.result(m, `{}`)
	case "Page.navigate":
		if f.navErr {
			f.emit(fmt.Sprintf(`{"id":%d,"error":{"code":-32000,"message":"Cannot navigate to invalid URL"}}`, m.ID), m.SessionID)
			return nil
		}
		f.result(m, `{"frameId":"F"}`)
	case "Test.hang": // no response
	case "Test.die":
		f.once.Do(func() { close(f.done) })
	default:
		f.result(m, `{}`)
	}
	return nil
}

// target returns the target of a session (reads under the lock).
func (f *fakeChrome) target(session string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sessions[session]
}

// waitFor waits until the upstream receives a message with the given method.
func (f *fakeChrome) waitFor(method string, d time.Duration) (fakeMsg, bool) {
	deadline := time.After(d)
	for {
		select {
		case m := <-f.gotCh:
			if m.Method == method {
				return m, true
			}
		case <-deadline:
			return fakeMsg{}, false
		}
	}
}

// last returns the last message with the given method received by the upstream.
func (f *fakeChrome) last(method string) fakeMsg {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.got) - 1; i >= 0; i-- {
		if f.got[i].Method == method {
			return f.got[i]
		}
	}
	return fakeMsg{}
}

// methods returns the methods received by the upstream.
func (f *fakeChrome) methods() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, m := range f.got {
		out = append(out, m.Method)
	}
	return out
}

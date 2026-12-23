package api

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func freeAddr(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return addr
}

func TestServerClient(t *testing.T) {
	addr := freeAddr(t)
	s := NewServer()
	s.Handle("/health", func([]byte) (any, error) { return Health{OK: true, PID: 7}, nil })
	s.Handle("/start", func(b []byte) (any, error) {
		var r StartReq
		if err := Decode(b, &r); err != nil {
			return nil, err
		}
		if r.Owner == "" {
			return nil, BadRequest("missing owner")
		}
		return StartResp{Port: 9534, WindowName: r.Owner}, nil
	})
	s.Handle("/stop", func(b []byte) (any, error) { return nil, Conflict("port %d is held by someone else", 9535) })
	s.Handle("/env", func(b []byte) (any, error) {
		var r PortReq
		Decode(b, &r)
		return "export CDP_URL=http://127.0.0.1:" + itoa(r.Port) + "\n", nil
	})
	s.Handle("/boom", func([]byte) (any, error) { return nil, errors.New("internal error") })
	if err := s.Listen(addr); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c := Client{Base: "http://" + addr}

	if !c.Running() {
		t.Fatal("should be running")
	}
	var sr StartResp
	if err := c.Call("/start", StartReq{Owner: "agentA"}, &sr, 5*time.Second); err != nil || sr.Port != 9534 || sr.WindowName != "agentA" {
		t.Fatalf("%+v %v", sr, err)
	}
	if err := c.Call("/start", StartReq{}, nil, 5*time.Second); err == nil || err.Error() != "missing owner" {
		t.Errorf("a 400 error should have the text: %v", err)
	}
	if err := c.Call("/start", map[string]any{"ownr": "x"}, nil, 5*time.Second); err == nil || !strings.Contains(err.Error(), "malformed request") {
		t.Errorf("an unknown field should fail: %v", err)
	}
	// /reap does not accept includeUnregistered (strict decoding, unknown fields get 400)
	if err := Decode([]byte(`{"idle":"30m","includeUnregistered":true}`), &ReapReq{}); err == nil || !strings.Contains(err.Error(), "malformed request") {
		t.Errorf("includeUnregistered should fail as an unknown field: %v", err)
	}
	if err := c.Call("/stop", PortReq{Port: 9535}, nil, 5*time.Second); err == nil || !strings.Contains(err.Error(), "held by someone else") {
		t.Errorf("409: %v", err)
	}
	if err := c.Call("/boom", nil, nil, 5*time.Second); err == nil || err.Error() != "internal error" {
		t.Errorf("500: %v", err)
	}
	// GET with query parameters (how a shell gets env with curl); a text result is returned unchanged
	r, err := http.Get("http://" + addr + "/env?port=9536")
	if err != nil {
		t.Fatal(err)
	}
	var buf [64]byte
	n, _ := r.Body.Read(buf[:])
	r.Body.Close()
	if got := string(buf[:n]); got != "export CDP_URL=http://127.0.0.1:9536\n" || !strings.HasPrefix(r.Header.Get("Content-Type"), "text/plain") {
		t.Errorf("GET text: %q %s", got, r.Header.Get("Content-Type"))
	}
	var raw json.RawMessage
	if err := c.Call("/start", StartReq{Owner: "b"}, &raw, time.Second); err != nil || !strings.Contains(string(raw), `"port": 9534`) {
		t.Errorf("RawMessage: %s %v", raw, err)
	}
	// serve is not there
	if err := (Client{Base: "http://" + freeAddr(t)}).Call("/health", nil, nil, time.Second); !errors.Is(err, ErrNotRunning) {
		t.Errorf("no connection should give ErrNotRunning: %v", err)
	}
	// a second serve cannot listen on the same address
	if err := NewServer().Listen(addr); err == nil {
		t.Error("should fail when the address is in use")
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestRequestBodyFromQuery(t *testing.T) {
	req, _ := http.NewRequest("GET", "/status?format=text&port=9534&dry=true", nil)
	b, _ := requestBody(req)
	var m map[string]any
	json.Unmarshal(b, &m)
	if m["format"] != "text" || m["port"] != float64(9534) || m["dry"] != true {
		t.Errorf("%s", b)
	}
}

func TestLocalStartRequestDecode(t *testing.T) {
	var r StartReq
	request := []byte(`{"owner":"agent","caller":"bash(123)","waitSec":300,"keepState":true}`)
	if err := Decode(request, &r); err != nil {
		t.Fatal(err)
	}
	if r.Owner != "agent" || r.Caller != "bash(123)" || r.WaitSec != 300 || !r.KeepState {
		t.Fatalf("fields of a local /start request were not fully decoded: %+v", r)
	}
}

// errBody sends a request and returns the status and machine code of the error response.
func errBody(t *testing.T, url, body string) (int, Error) {
	t.Helper()
	r, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	var e Error
	if err := json.NewDecoder(r.Body).Decode(&e); err != nil {
		t.Fatal(err)
	}
	return r.StatusCode, e
}

// Strict decoding: unknown fields, wrong types, extra content after the JSON and bodies over 1 MiB all get 400 bad_request.
func TestStrictDecode(t *testing.T) {
	addr := freeAddr(t)
	s := NewServer()
	s.Handle("/start", func(b []byte) (any, error) {
		var r StartReq
		if err := Decode(b, &r); err != nil {
			return nil, err
		}
		return r, nil
	})
	s.Handle("/health", func(b []byte) (any, error) { return Health{OK: true}, NoParams(b) })
	if err := s.Listen(addr); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	url := "http://" + addr + "/start"
	for _, body := range []string{
		`{"owner":"a","jobId":"x"}`,        // unknown field
		`{"owner":1}`,                      // wrong type
		`{"owner":"a"}{"owner":"b"}`,       // extra content
		`{"owner":"a"}}`,                   // extra closing brace
		`{"owner":"a","lease":{"x":true}}`, // unknown field in a nested object
		`{"owner":"a","lease":{"idleCleanup":1}}`,
		`{"owner":"` + strings.Repeat("a", 1<<20) + `"}`, // over 1 MiB
	} {
		if code, e := errBody(t, url, body); code != 400 || e.Code != CodeBadRequest || e.Error == "" {
			t.Errorf("%.60s: %d %+v", body, code, e)
		}
	}
	if code, e := errBody(t, "http://"+addr+"/health", `{"x":1}`); code != 400 || e.Code != CodeBadRequest {
		t.Errorf("route without parameters given a parameter: %d %+v", code, e)
	}
	r, err := http.Post(url, "application/json", strings.NewReader(`{"owner":"a","lease":{"idleCleanup":true}}`))
	if err != nil || r.StatusCode != 200 {
		t.Fatalf("valid request: %v %v", r, err)
	}
	r.Body.Close()
}

// The error body has the machine code: Kind for a StatusError (the default for the status if empty), 500 internal for other errors; close_unconfirmed has attempts / lastError.
func TestErrorCodes(t *testing.T) {
	addr := freeAddr(t)
	s := NewServer()
	s.Handle("/a", func([]byte) (any, error) { return nil, Fail(409, CodeQueueTimeout, "queue timeout") })
	s.Handle("/b", func([]byte) (any, error) { return nil, errors.New("internal") })
	s.Handle("/c", func([]byte) (any, error) {
		return nil, &StatusError{Code: 503, Kind: CodeCloseUnconfirmed, Msg: "not confirmed", Attempts: 3, LastError: "x"}
	})
	s.Handle("/d", func([]byte) (any, error) { return nil, Conflict("conflict") })
	if err := s.Listen(addr); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for route, want := range map[string]struct {
		status int
		code   string
	}{"/a": {409, CodeQueueTimeout}, "/b": {500, CodeInternal}, "/c": {503, CodeCloseUnconfirmed}, "/d": {409, CodeConflict}} {
		code, e := errBody(t, "http://"+addr+route, "{}")
		if code != want.status || e.Code != want.code {
			t.Errorf("%s: %d %+v", route, code, e)
		}
		if route == "/c" && (e.Attempts != 3 || e.LastError != "x") {
			t.Errorf("close_unconfirmed should have attempts / lastError: %+v", e)
		}
	}
}

// The context returned by Before reaches the handler (the identity verified by the server is passed in the context, not injected into the body).
func TestBeforeContextReachesHandler(t *testing.T) {
	type key struct{}
	addr := freeAddr(t)
	s := NewServer()
	s.Before = func(ctx context.Context, route string, body []byte, token string) (context.Context, func(), error) {
		if token == "bad" {
			return nil, nil, Fail(403, CodeForbidden, "token does not match")
		}
		return context.WithValue(ctx, key{}, token), nil, nil
	}
	s.HandleContext("/x", func(ctx context.Context, b []byte) (any, error) {
		return map[string]any{"token": ctx.Value(key{})}, nil
	})
	if err := s.Listen(addr); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var out map[string]any
	if err := (Client{Base: "http://" + addr, Token: "t1"}).Call("/x", nil, &out, time.Second); err != nil || out["token"] != "t1" {
		t.Fatalf("%v %v", out, err)
	}
	req, _ := http.NewRequest("POST", "http://"+addr+"/x", strings.NewReader("{}"))
	req.Header.Set("X-Wingrid-Token", "bad")
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != 403 {
		t.Fatalf("the error from Before should be returned unchanged: %d", r.StatusCode)
	}
}

// fixtureCase is one case of testdata/http-contract.json.
type fixtureCase struct {
	Name     string          `json:"name"`
	Route    string          `json:"route"`
	Token    bool            `json:"token"`
	Request  json.RawMessage `json:"request"`
	Status   int             `json:"status"`
	Response json.RawMessage `json:"response"`
}

// keyShape returns the field structure of a JSON value (field names of objects, recursively; nil for other values).
func keyShape(t *testing.T, raw []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	var shape func(any) any
	shape = func(v any) any {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		out := map[string]any{}
		for k, x := range m {
			out[k] = shape(x)
		}
		return out
	}
	return shape(v)
}

// Shared samples: each request is strictly decoded as the request type of its route (only 400 bad_request cases may fail to decode); each response is
// strictly decoded as its api type and encoded again, and must have the same set of fields (nested objects included) as the sample.
func TestSharedFixture(t *testing.T) {
	b, err := os.ReadFile("../../testdata/http-contract.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx struct {
		Cases []fixtureCase `json:"cases"`
	}
	if err := json.Unmarshal(b, &fx); err != nil {
		t.Fatal(err)
	}
	types := map[string]func() (any, any){
		"/start":  func() (any, any) { return new(StartReq), new(StartResp) },
		"/renew":  func() (any, any) { return new(RenewReq), new(RenewResp) },
		"/stop":   func() (any, any) { return new(StopReq), new(StopResp) },
		"/lock":   func() (any, any) { return new(LockReq), new(LockResp) },
		"/unlock": func() (any, any) { return new(UnlockReq), new(UnlockResp) },
		"/keep":   func() (any, any) { return new(KeepReq), new(KeepResp) },
	}
	rejected := 0
	for _, c := range fx.Cases {
		mk, ok := types[c.Route]
		if !ok {
			t.Errorf("%s: unknown route %s", c.Name, c.Route)
			continue
		}
		req, resp := mk()
		if err := Decode(c.Request, req); err != nil {
			rejected++
			var e Error
			_ = json.Unmarshal(c.Response, &e)
			if c.Status != 400 || e.Code != CodeBadRequest {
				t.Errorf("%s: the request cannot be decoded but the sample is not 400 bad_request: %v", c.Name, err)
			}
		}
		if c.Status != 200 {
			resp = new(Error)
		}
		if err := Decode(c.Response, resp); err != nil {
			t.Errorf("%s: decoding the response: %v", c.Name, err)
			continue
		}
		out, _ := json.Marshal(resp)
		if got, want := keyShape(t, out), keyShape(t, c.Response); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: different fields\ngot  %v\nwant %v", c.Name, got, want)
		}
	}
	if rejected != 1 {
		t.Errorf("only start-unknown-field should fail to decode, got %d", rejected)
	}
}

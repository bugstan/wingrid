package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bugstan/wingrid/internal/i18n"
)

// HandlerFunc handles a route: body is the request JSON (built from the query parameters for GET); the return value is encoded as JSON (a string is returned as plain text).
type HandlerFunc func(body []byte) (any, error)

// Machine codes of error responses (Error.Code). The HTTP status carries the main meaning; code tells apart the reasons behind the same status.
const (
	CodeBadRequest       = "bad_request"       // 400: decoding failed or a value is out of range
	CodeForbidden        = "forbidden"         // 403: X-Wingrid-Token is missing or does not match the token recorded for the instance / lease
	CodeQueueTimeout     = "queue_timeout"     // 409: /start waited in the queue longer than waitSec
	CodeAllocFailed      = "alloc_failed"      // 409: /start group request failed, or no monitor can satisfy it
	CodeSlotBusy         = "slot_busy"         // 409: the slot given to /start is occupied
	CodeLockTimeout      = "lock_timeout"      // 409: /lock waited the full waitSec
	CodeUnitsMismatch    = "units_mismatch"    // 409: /lock is already held with different units
	CodeNotHeld          = "not_held"          // 409: /unlock of a lock that this instance does not hold
	CodeSessionLocked    = "session_locked"    // 409: /lock rec while the session is locked or the screen is off (also if that happens while waiting)
	CodeConflict         = "conflict"          // 409: other conflicts (routes without a separate reason)
	CodeInstanceGone     = "instance_gone"     // 410: the instance has exited or is closing
	CodeLeaseGone        = "lease_gone"        // 410: the lease is unknown, expired or closed
	CodeStartFailed      = "start_failed"      // 503: Chrome failed to start and the like
	CodeCloseUnconfirmed = "close_unconfirmed" // 503: no close receipt within the time limit (retries continue in the background)
	CodeServeQuitting    = "serve_quitting"    // 503: serve is quitting
	CodeInternal         = "internal"          // 500: uncategorized internal error
)

// StatusError is an error with an HTTP status and a machine code (any other error becomes 500 internal).
type StatusError struct {
	Code      int    // HTTP status
	Kind      string // machine code (code in the response body); the default for the status if empty
	Msg       string
	Attempts  int    // close_unconfirmed: number of attempts so far
	LastError string // close_unconfirmed: last error
}

func (e *StatusError) Error() string { return e.Msg }

// Fail builds an error with a status and a machine code.
func Fail(status int, code, format string, a ...any) error {
	return &StatusError{Code: status, Kind: code, Msg: fmt.Sprintf(format, a...)}
}

// BadRequest / Conflict build common errors.
func BadRequest(format string, a ...any) error {
	return Fail(http.StatusBadRequest, CodeBadRequest, format, a...)
}
func Conflict(format string, a ...any) error {
	return Fail(http.StatusConflict, CodeConflict, format, a...)
}

// errCode returns the HTTP status and machine code of an error.
func errCode(err error) (int, string) {
	var se *StatusError
	if !errors.As(err, &se) {
		return http.StatusInternalServerError, CodeInternal
	}
	if se.Kind != "" {
		return se.Code, se.Kind
	}
	switch se.Code {
	case http.StatusBadRequest:
		return se.Code, CodeBadRequest
	case http.StatusForbidden:
		return se.Code, CodeForbidden
	case http.StatusConflict:
		return se.Code, CodeConflict
	case http.StatusGone:
		return se.Code, CodeInstanceGone
	}
	return se.Code, CodeInternal
}

// Server is the server side of the control interface.
type Server struct {
	// Before runs before the handler (checks the token of the instance): the returned context goes to the handler (with the identity verified by the server), and finish runs after the handler returns.
	Before func(ctx context.Context, route string, body []byte, token string) (context.Context, func(), error)
	mux    *http.ServeMux
	srv    *http.Server
	ln     net.Listener
}

// NewServer creates a server (not listening yet).
func NewServer() *Server {
	s := &Server{mux: http.NewServeMux()}
	s.srv = &http.Server{Handler: s.mux, ReadHeaderTimeout: 10 * time.Second}
	return s
}

// Handle registers a route (such as "/start").
func (s *Server) Handle(route string, h HandlerFunc) {
	s.HandleContext(route, func(_ context.Context, body []byte) (any, error) { return h(body) })
}

// HandleContext is for requests that wait for resources: the wait ends when the connection is canceled.
func (s *Server) HandleContext(route string, h func(context.Context, []byte) (any, error)) {
	s.mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
		if err := checkCaller(route, r); err != nil {
			writeErr(w, err)
			return
		}
		body, err := requestBody(r)
		if err != nil {
			writeErr(w, BadRequest("%v", err))
			return
		}
		ctx := r.Context()
		if s.Before != nil {
			var finish func()
			ctx, finish, err = s.Before(ctx, route, body, r.Header.Get("X-Wingrid-Token"))
			if err != nil {
				writeErr(w, err)
				return
			}
			if finish != nil {
				defer finish()
			}
		}
		out, err := h(ctx, body)
		if err != nil {
			writeErr(w, err)
			return
		}
		if text, ok := out.(string); ok {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			io.WriteString(w, text)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		b, _ := json.MarshalIndent(out, "", "  ")
		w.Write(append(b, '\n'))
	})
}

// getRoutes are the read-only routes that also accept GET; all others only accept POST.
var getRoutes = map[string]bool{"/status": true, "/env": true, "/health": true, "/now": true, "/version": true, "/slots": true}

// checkCaller refuses requests from web pages in a browser: any page can send requests to a loopback address, and the global management routes trust local callers.
// Host must be a loopback address (against DNS rebinding). A request with Origin was sent by a page script. GET requests without Origin, such as <img>,
// only reach the read-only routes, and the page cannot read the response.
func checkCaller(route string, r *http.Request) error {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return Fail(http.StatusForbidden, CodeForbidden, i18n.T("Host %q is not a loopback address", "Host %q 不是回环地址"), r.Host)
	}
	if r.Header.Get("Origin") != "" {
		return Fail(http.StatusForbidden, CodeForbidden, "%s", i18n.T("requests from web pages are not accepted", "不受理网页发出的请求"))
	}
	if r.Method != http.MethodPost && !(r.Method == http.MethodGet && getRoutes[route]) {
		return Fail(http.StatusMethodNotAllowed, CodeBadRequest, i18n.T("%s does not accept %s", "%s 不接受 %s"), route, r.Method)
	}
	return nil
}

// maxBody is the limit of the request body (1 MiB); larger bodies get 400.
const maxBody = 1 << 20

// requestBody returns the request JSON: the body for POST; for GET, JSON built from the query parameters (numbers and true / false keep their types).
func requestBody(r *http.Request) ([]byte, error) {
	if r.Method == http.MethodPost {
		b, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
		if err != nil {
			return nil, err
		}
		if len(b) > maxBody {
			return nil, fmt.Errorf(i18n.T("request body is larger than %d bytes", "请求体超过 %d 字节"), maxBody)
		}
		if len(b) == 0 {
			return []byte("{}"), nil
		}
		return b, nil
	}
	m := map[string]any{}
	for k, v := range r.URL.Query() {
		if len(v) == 0 {
			continue
		}
		switch {
		case v[0] == "true" || v[0] == "false":
			m[k] = v[0] == "true"
		default:
			if n, err := strconv.ParseInt(v[0], 10, 64); err == nil {
				m[k] = n
			} else {
				m[k] = v[0]
			}
		}
	}
	return json.Marshal(m)
}

func writeErr(w http.ResponseWriter, err error) {
	status, code := errCode(err)
	body := Error{Error: err.Error(), Code: code}
	var se *StatusError
	if errors.As(err, &se) {
		body.Attempts, body.LastError = se.Attempts, se.LastError
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	b, _ := json.Marshal(body)
	w.Write(append(b, '\n'))
}

// Listen listens on addr (it fails if the address is in use, which means that a serve is already running).
func (s *Server) Listen(addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	s.ln = ln
	go s.srv.Serve(ln)
	return nil
}

// Close stops the server.
func (s *Server) Close() error { return s.srv.Close() }

// Decode strictly decodes the request JSON into v: unknown fields, wrong types and extra content after the JSON all get 400.
func Decode(body []byte, v any) error {
	dec := json.NewDecoder(bytesReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return BadRequest(i18n.T("malformed request: %v", "请求格式错误：%v"), err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return BadRequest("%s", i18n.T("malformed request: extra content after the JSON", "请求格式错误：JSON 之后还有多余内容"))
	}
	return nil
}

// NoParams checks that the body of a route without parameters is an empty object.
func NoParams(body []byte) error { return Decode(body, &struct{}{}) }

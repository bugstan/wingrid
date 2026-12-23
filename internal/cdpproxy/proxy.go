// Package cdpproxy is the CDP proxy in front of a Chrome instance: clients always connect to the proxy, which reaches Chrome over
// a single browser-level upstream (the CDP pipe) and makes sure that clients cannot bring instance windows to the foreground
// (rules in RewriteClientMsg; newly attached page / iframe sessions get focus emulation).
//
// Multiplexing: there is only one upstream connection. Each client WebSocket has its own "root session" upstream: a browser session opened with
// Target.attachToBrowserTarget for browser-level connections, a page session attached with Target.attachToTarget{flatten:true} for page-level
// connections (/devtools/page/<id>). Client messages without a sessionId get the root session added. Upstream message ids are remapped
// (client commands count from 1, the proxy's own commands from ProxyIDBase): responses go back to the client that sent the command,
// events go to the client that owns their sessionId, and the root sessionId is removed before a message reaches the client.
// Child sessions that a client opens in its own session (setAutoAttach / attachToTarget) get their owner from Target.attachedToTarget.
// The Target domain state of each client (setDiscoverTargets / setAutoAttach) lives in its own browser session and Chrome sends Target.*
// events to the client that subscribed, so clients do not affect each other. When a client disconnects, the proxy detaches its root session
// (Chrome then detaches its child sessions).
//
// HTTP /json/* is implemented entirely by the proxy over CDP (it does not need Chrome's HTTP port). The package is platform-independent and can be tested on Linux.
package cdpproxy

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bugstan/wingrid/internal/i18n"
)

// Options holds the proxy parameters.
type Options struct {
	Token  string   // instance token (required): HTTP and WebSocket paths must start with /<token>
	Listen string   // "127.0.0.1:9534"
	Up     Upstream // browser-level upstream; owned by the proxy and closed by Close
	OnNote func(Note)
	Logf   func(string, ...any)
}

// Session is the direct session used by serve itself: not rewritten and not counted as a client.
type Session interface {
	Call(method string, params, out any) error
}

// SessionCaller is a Session that can also call into child sessions (a sessionId in flatten mode); the session returned by Proxy.Session implements it.
type SessionCaller interface {
	CallIn(sessionID, method string, params, out any) error
}

// CallTimeout is the timeout of the proxy's own commands.
var CallTimeout = 30 * time.Second

// Proxy is the CDP proxy of one instance.
type Proxy struct {
	opt       Options
	ln        net.Listener
	up        Upstream
	browserID string

	mu          sync.Mutex
	conns       map[net.Conn]bool
	clients     map[*client]bool
	pending     map[int64]pend        // forwarded client commands: upstream id -> client and original id
	waiters     map[int64]chan []byte // the proxy's own commands
	owners      map[string]*client    // sessionId -> owning client
	version     []byte                // /json/version built from Browser.getVersion (without addresses)
	lastRequest time.Time
	active      int
	retiring    bool
	closed      bool
	err         error // why the upstream disconnected
	done        chan struct{}

	clientIDs   atomic.Int64
	internalIDs atomic.Int64
}

type pend struct {
	c      *client
	id     json.RawMessage
	method string
}

// Start listens on opt.Listen and starts reading the upstream.
func Start(opt Options) (*Proxy, error) {
	if opt.Up == nil {
		return nil, errors.New(i18n.T("missing upstream", "缺少上游"))
	}
	if opt.Token == "" {
		return nil, errors.New(i18n.T("missing instance token", "缺少实例凭据"))
	}
	ln, err := net.Listen("tcp", opt.Listen)
	if err != nil {
		return nil, err
	}
	var id [16]byte
	rand.Read(id[:])
	h := hex.EncodeToString(id[:])
	p := &Proxy{
		opt: opt, ln: ln, up: opt.Up,
		browserID: fmt.Sprintf("%s-%s-%s-%s-%s", h[:8], h[8:12], h[12:16], h[16:20], h[20:]),
		conns:     map[net.Conn]bool{}, clients: map[*client]bool{}, pending: map[int64]pend{},
		waiters: map[int64]chan []byte{}, owners: map[string]*client{}, done: make(chan struct{}),
	}
	p.lastRequest = time.Now()
	go p.readUp()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			if !p.track(c, true) {
				c.Close()
				return
			}
			go p.serveConn(c)
		}
	}()
	return p, nil
}

// Addr returns the listening address.
func (p *Proxy) Addr() string { return p.ln.Addr().String() }

// Done is closed after the upstream disconnects (Chrome exited) or the proxy is closed.
func (p *Proxy) Done() <-chan struct{} { return p.done }

// Err returns why the upstream disconnected (nil while connected).
func (p *Proxy) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

// Close stops listening, disconnects all clients and closes the upstream. Chrome shuts the browser down normally once its pipe is closed.
func (p *Proxy) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	conns := p.conns
	p.conns = map[net.Conn]bool{}
	p.mu.Unlock()
	p.ln.Close()
	p.shutdown(errors.New(i18n.T("proxy closed", "代理已关闭")))
	for c := range conns {
		c.Close()
	}
	return p.up.Close()
}

// RequestBrowserClose only sends the normal exit command: it does not wait for a response and does not disconnect clients or the upstream.
// The caller must wait for the process to exit before releasing the proxy; a successful send does not mean that Chrome has exited.
func (p *Proxy) RequestBrowserClose() error {
	return p.fire("", "Browser.close", nil)
}

func (p *Proxy) logf(f string, a ...any) {
	if p.opt.Logf != nil {
		p.opt.Logf(f, a...)
	}
}

func (p *Proxy) note(n Note) {
	p.logf("proxy %s: %s %s", p.Addr(), map[string]string{"block": "blocked", "rewrite": "rewrote", "inject": "injected"}[n.Action], n.Method)
	if p.opt.OnNote != nil {
		p.opt.OnNote(n)
	}
}

func (p *Proxy) track(c net.Conn, add bool) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if add {
		if p.closed {
			return false
		}
		p.conns[c] = true
	} else {
		delete(p.conns, c)
	}
	return true
}

// shutdown marks the upstream as disconnected (once) and disconnects all clients (with a close frame, so that they notice immediately).
func (p *Proxy) shutdown(err error) {
	p.mu.Lock()
	if p.err != nil {
		p.mu.Unlock()
		return
	}
	p.err = err
	close(p.done)
	cs := make([]*client, 0, len(p.clients))
	for c := range p.clients {
		cs = append(cs, c)
	}
	p.mu.Unlock()
	for _, c := range cs {
		c.close(true)
	}
}

func (p *Proxy) dead() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

// ---------- upstream ----------

func (p *Proxy) readUp() {
	for {
		msg, err := p.up.Recv()
		if err != nil {
			p.logf("proxy %s: upstream disconnected: %v", p.Addr(), err)
			p.shutdown(fmt.Errorf(i18n.T("upstream disconnected: %w", "上游断开：%w"), err))
			return
		}
		p.dispatch(msg)
	}
}

func (p *Proxy) dispatch(msg []byte) {
	e, ok := parseEnvelope(msg)
	if !ok {
		return
	}
	if e.isResp {
		p.onResponse(e, msg)
	} else {
		p.onEvent(e, msg)
	}
}

func (p *Proxy) onResponse(e envelope, msg []byte) {
	p.mu.Lock()
	if e.id >= ProxyIDBase {
		ch := p.waiters[e.id]
		delete(p.waiters, e.id)
		p.mu.Unlock()
		if ch != nil {
			ch <- msg
		}
		return
	}
	pd, has := p.pending[e.id]
	delete(p.pending, e.id)
	if has {
		p.lastRequest = time.Now()
	}
	if has && (pd.method == "Target.attachToTarget" || pd.method == "Target.attachToBrowserTarget") && len(msg) < inspectLimit {
		var r struct {
			Result struct {
				SessionID string `json:"sessionId"`
			} `json:"result"`
		}
		if json.Unmarshal(msg, &r) == nil && r.Result.SessionID != "" && p.owners[r.Result.SessionID] == nil && !pd.c.isClosed() {
			p.owners[r.Result.SessionID] = pd.c
		}
	}
	p.mu.Unlock()
	if !has {
		return
	}
	pd.c.send(rewriteResponse(msg, pd.id, pd.c.root))
}

// targetEvent holds the parameters of Target.attachedToTarget / detachedFromTarget.
type targetEvent struct {
	Params struct {
		SessionID  string `json:"sessionId"`
		TargetInfo struct {
			Type string `json:"type"`
		} `json:"targetInfo"`
	} `json:"params"`
}

func (p *Proxy) onEvent(e envelope, msg []byte) {
	var te targetEvent
	isAttach, isDetach := e.method == "Target.attachedToTarget", e.method == "Target.detachedFromTarget"
	if isAttach || isDetach {
		_ = json.Unmarshal(msg, &te)
	}
	child := te.Params.SessionID
	if e.session == "" {
		// Events on the root connection only come from the proxy's own attachments. When a client's root session is detached (page closed or crashed),
		// disconnect that client, just as closing a page drops the WebSocket on a direct connection.
		if isDetach && child != "" {
			p.mu.Lock()
			c := p.owners[child]
			if c != nil && c.root == child {
				delete(p.owners, child)
			} else {
				c = nil
			}
			p.mu.Unlock()
			if c != nil {
				c.close(true)
			}
		}
		return
	}
	p.mu.Lock()
	c := p.owners[e.session]
	if c != nil && isAttach && child != "" {
		p.owners[child] = c
	}
	p.mu.Unlock()
	if c == nil {
		return
	}
	if isAttach && child != "" {
		if t := te.Params.TargetInfo.Type; t == "page" || t == "iframe" {
			if p.fire(child, "Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true}) == nil {
				p.note(Note{"inject", "Emulation.setFocusEmulationEnabled"})
			}
		}
	}
	if e.session == c.root {
		msg = stripSession(msg, c.root)
	}
	c.send(msg)
	if isDetach && child != "" {
		p.mu.Lock()
		if p.owners[child] == c {
			delete(p.owners, child)
		}
		p.mu.Unlock()
	}
}

// fire sends one of the proxy's own commands without waiting for the response (onResponse drops it because nobody is waiting).
func (p *Proxy) fire(session, method string, params any) error {
	if p.dead() {
		return p.Err()
	}
	return p.up.Send(commandMsg(ProxyIDBase+p.internalIDs.Add(1), session, method, params))
}

// call sends one of the proxy's own commands, waits for the response and returns its result.
func (p *Proxy) call(session, method string, params any) (json.RawMessage, error) {
	id := ProxyIDBase + p.internalIDs.Add(1)
	ch := make(chan []byte, 1)
	p.mu.Lock()
	if p.err != nil {
		err := p.err
		p.mu.Unlock()
		return nil, err
	}
	p.waiters[id] = ch
	p.mu.Unlock()
	drop := func() {
		p.mu.Lock()
		delete(p.waiters, id)
		p.mu.Unlock()
	}
	if err := p.up.Send(commandMsg(id, session, method, params)); err != nil {
		drop()
		return nil, err
	}
	t := time.NewTimer(CallTimeout)
	defer t.Stop()
	select {
	case msg := <-ch:
		var r struct {
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(msg, &r); err != nil {
			return nil, err
		}
		if r.Error != nil {
			return nil, fmt.Errorf(i18n.T("%s: %s", "%s：%s"), method, r.Error.Message)
		}
		return r.Result, nil
	case <-p.done:
		drop()
		return nil, p.Err()
	case <-t.C:
		drop()
		return nil, fmt.Errorf(i18n.T("%s: no response within %v", "%s：%v 内没有响应"), method, CallTimeout)
	}
}

// ---------- sessions used by serve ----------

type session struct{ p *Proxy }

// Session returns the session used by serve itself (the proxy's root connection: not rewritten, not counted as a client).
func (p *Proxy) Session() Session { return session{p} }

func (s session) Call(method string, params, out any) error { return s.CallIn("", method, params, out) }

func (s session) CallIn(sessionID, method string, params, out any) error {
	r, err := s.p.call(sessionID, method, params)
	if err != nil || out == nil {
		return err
	}
	return json.Unmarshal(r, out)
}

// ---------- clients ----------

type client struct {
	p      *Proxy
	ws     *wsConn
	root   string // the client's root session (this sessionId is removed from messages to the client)
	page   bool   // page-level connection
	out    chan []byte
	quit   chan struct{}
	once   sync.Once
	closed atomic.Bool
}

const clientQueue = 4096 // send queue per client; a backlog this long means the client has stopped reading, so it is disconnected (it must not stall the upstream and other clients)

func (c *client) isClosed() bool { return c.closed.Load() }

func (c *client) send(msg []byte) {
	if c.isClosed() {
		return
	}
	select {
	case c.out <- msg:
	case <-c.quit:
	default:
		c.p.logf("proxy %s: client backlog too long, disconnecting", c.p.Addr())
		go c.close(true)
	}
}

func (c *client) writeLoop() {
	for {
		select {
		case msg := <-c.out:
			if c.ws.write(opText, msg) != nil {
				go c.close(false)
				return
			}
		case <-c.quit:
			return
		}
	}
}

// close disconnects the client: drops its session ownership and unfinished commands and detaches its root session (child sessions go with it).
func (c *client) close(sendClose bool) {
	c.once.Do(func() {
		c.closed.Store(true)
		close(c.quit)
		if sendClose {
			c.ws.c.SetWriteDeadline(time.Now().Add(time.Second))
			c.ws.write(opClose, []byte{0x03, 0xE8}) // 1000: normal closure
		}
		c.ws.c.Close()
		p := c.p
		p.mu.Lock()
		delete(p.clients, c)
		for s, o := range p.owners {
			if o == c {
				delete(p.owners, s)
			}
		}
		for id, pd := range p.pending {
			if pd.c == c {
				delete(p.pending, id)
			}
		}
		p.mu.Unlock()
		if c.root != "" && !p.dead() {
			p.fire("", "Target.detachFromTarget", map[string]any{"sessionId": c.root})
		}
	})
}

func (c *client) readLoop() {
	defer c.close(false)
	for {
		op, msg, err := c.ws.readMessage()
		if err != nil {
			return
		}
		if op == opClose {
			c.ws.write(opClose, msg)
			return
		}
		if op != opText {
			continue
		}
		finish, err := c.p.BeginUse()
		if err != nil {
			return
		}
		out, reply, n := RewriteClientMsg(msg)
		if n != nil {
			c.p.note(*n)
		}
		if reply != nil {
			c.send(reply)
		}
		if out != nil {
			c.p.forward(c, out)
		}
		finish()
	}
}

// forward remaps the id of a client command, adds the root session and sends it upstream (RewriteClientMsg has already checked that msg is valid JSON).
func (p *Proxy) forward(c *client, msg []byte) {
	var m map[string]json.RawMessage
	_ = json.Unmarshal(msg, &m)
	rawID, has := m["id"]
	if _, err := strconv.ParseInt(string(rawID), 10, 64); !has || err != nil {
		c.send([]byte(`{"error":{"code":-32600,"message":"Message must have integer 'id' property"}}`))
		return
	}
	var method string
	_ = json.Unmarshal(m["method"], &method)
	sid := c.root
	if raw, has := m["sessionId"]; has {
		sid = ""
		_ = json.Unmarshal(raw, &sid) // anything but a string counts as empty
	}
	m["sessionId"] = marshal(sid)
	id := p.clientIDs.Add(1)
	m["id"] = json.RawMessage(strconv.FormatInt(id, 10))
	p.mu.Lock()
	if c.isClosed() {
		p.mu.Unlock()
		return
	}
	p.pending[id] = pend{c: c, id: rawID, method: method}
	p.mu.Unlock()
	if err := p.up.Send(marshal(m)); err != nil {
		p.mu.Lock()
		delete(p.pending, id)
		p.mu.Unlock()
		c.close(true)
	}
}

// ---------- HTTP and WebSocket entry ----------

func (p *Proxy) serveConn(c net.Conn) {
	defer func() {
		p.track(c, false)
		c.Close()
	}()
	br := bufio.NewReaderSize(c, 64<<10)
	c.SetReadDeadline(time.Now().Add(15 * time.Second))
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	c.SetReadDeadline(time.Time{})
	prefix := "/" + p.opt.Token
	if !strings.HasPrefix(req.URL.Path, prefix+"/") {
		respond(c, 403, "text/plain", []byte(i18n.T("instance token expired or missing", "实例凭据已失效或缺失")))
		return
	}
	req.URL.Path = strings.TrimPrefix(req.URL.Path, prefix)
	if p.dead() {
		respond(c, 502, "text/plain; charset=UTF-8", []byte(i18n.T("Chrome instance disconnected: ", "Chrome 实例已断开：")+errString(p.Err())))
		return
	}
	finish, useErr := p.BeginUse()
	if useErr != nil {
		respond(c, 410, "text/plain", []byte(useErr.Error()))
		return
	}
	defer finish()
	if strings.EqualFold(req.Header.Get("Upgrade"), "websocket") {
		finish()
		p.serveWS(c, br, req)
		return
	}
	p.serveHTTP(c, req)
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (p *Proxy) serveWS(c net.Conn, br *bufio.Reader, req *http.Request) {
	key := req.Header.Get("Sec-WebSocket-Key")
	if key == "" {
		respond(c, 400, "text/plain", []byte(i18n.T("missing Sec-WebSocket-Key", "缺少 Sec-WebSocket-Key")))
		return
	}
	path := req.URL.Path
	cl := &client{p: p, out: make(chan []byte, clientQueue), quit: make(chan struct{})}
	switch {
	case strings.HasPrefix(path, "/devtools/browser/"):
		var r struct {
			SessionID string `json:"sessionId"`
		}
		if err := p.Session().Call("Target.attachToBrowserTarget", nil, &r); err != nil {
			respond(c, 502, "text/plain; charset=UTF-8", []byte(i18n.T("cannot connect to Chrome instance: ", "连不上 Chrome 实例：")+err.Error()))
			return
		}
		cl.root = r.SessionID
	case strings.HasPrefix(path, "/devtools/page/"):
		id := strings.TrimPrefix(path, "/devtools/page/")
		var r struct {
			SessionID string `json:"sessionId"`
		}
		if err := p.Session().Call("Target.attachToTarget", map[string]any{"targetId": id, "flatten": true}, &r); err != nil {
			respond(c, 404, "text/plain; charset=UTF-8", []byte("No such target id: "+id))
			return
		}
		cl.root, cl.page = r.SessionID, true
	default:
		respond(c, 404, "text/plain; charset=UTF-8", []byte("Not Found"))
		return
	}
	cl.ws = &wsConn{c: c, r: br}
	p.mu.Lock()
	if p.err != nil {
		p.mu.Unlock()
		p.fire("", "Target.detachFromTarget", map[string]any{"sessionId": cl.root})
		respond(c, 502, "text/plain; charset=UTF-8", []byte(i18n.T("Chrome instance disconnected", "Chrome 实例已断开")))
		return
	}
	p.clients[cl] = true
	p.owners[cl.root] = cl
	p.mu.Unlock()
	fmt.Fprintf(c, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", wsAccept(key))
	if cl.page {
		// Page-level connections get no attach event: enable focus emulation as soon as they connect.
		if p.fire(cl.root, "Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true}) == nil {
			p.note(Note{"inject", "Emulation.setFocusEmulationEnabled"})
		}
	}
	go cl.writeLoop()
	cl.readLoop()
}

package serve

// Token check per instance (guard) and the wiring of service leases (internal/lease).

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/lease"
	"github.com/bugstan/wingrid/internal/state"
)

// instIdent is the instance identity verified by the guard. It reaches the handlers through the request context, not through the request body.
type instIdent struct {
	port    int
	pid     uint32
	created int64
	token   string
	live    *liveInst
}

type identKey struct{}
type tokenKey struct{}

// identOf returns the instance identity verified by the guard; nil if the request has no port.
func identOf(ctx context.Context) *instIdent {
	id, _ := ctx.Value(identKey{}).(*instIdent)
	return id
}

// tokenOf returns X-Wingrid-Token from the request header (/renew and /stop{leaseId} compare it with the lease record).
func tokenOf(ctx context.Context) string {
	t, _ := ctx.Value(tokenKey{}).(string)
	return t
}

func gone(code, format string, a ...any) error { return api.Fail(http.StatusGone, code, format, a...) }

func forbidden(format string, a ...any) error {
	return api.Fail(http.StatusForbidden, api.CodeForbidden, format, a...)
}

// guardInstance checks the token on routes with a port: 410 instance_gone if the port has no managed instance or BeginUse fails (the instance is retiring or
// closed), 403 if there is an instance but the token does not match. Once passed, BeginUse counts one activity that ends when the handler returns.
// Global queries and manual management (no port) are not checked. The header token always goes into the context (/renew and /stop{leaseId} pass neither the
// guard nor BeginUse; their handlers compare it with the lease record).
func (s *server) guardInstance(ctx context.Context, route string, body []byte, token string) (context.Context, func(), error) {
	ctx = context.WithValue(ctx, tokenKey{}, token)
	var r struct {
		Port    int    `json:"port"`
		LeaseID string `json:"leaseId"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, nil, api.BadRequest(i18n.T("malformed request: %v", "请求格式错误：%v"), err)
	}
	if r.Port != 0 && r.LeaseID != "" {
		// Both forms of /stop given: 400 before the token check, whether or not the instance exists
		return nil, nil, api.BadRequest("%s", i18n.T("give exactly one of leaseId and port", "leaseId 与 port 须给且只给一个"))
	}
	if r.Port == 0 {
		return ctx, nil, nil
	}
	s.mu.Lock()
	live := s.live[r.Port]
	s.mu.Unlock()
	if live == nil {
		return nil, nil, gone(api.CodeInstanceGone, i18n.T("no managed instance on port %d (it exited or is closing), please request a new one", "端口 %d 没有在管实例（已退出或正在关闭），请重新申请"), r.Port)
	}
	l := live.link
	if l == nil || token == "" || token != l.p.Token() {
		return nil, nil, forbidden(i18n.T("the token does not match the instance on port %d (missing, no longer valid or not of this task)", "端口 %d 的实例凭据不符（凭据缺失、已失效或不属于本任务）"), r.Port)
	}
	finish, err := l.p.BeginUse()
	if err != nil {
		return nil, nil, gone(api.CodeInstanceGone, i18n.T("port %d: %v", "端口 %d：%v"), r.Port, err)
	}
	return context.WithValue(ctx, identKey{}, &instIdent{port: r.Port, pid: live.pid, created: live.created, token: token, live: live}), finish, nil
}

// exactLive checks that the instance verified by the guard is still there: live[port] is the same instance with unchanged PID, creation time and proxy token, and a leased instance still has an active lease.
func (s *server) exactLive(id *instIdent) error {
	s.mu.Lock()
	l := s.live[id.port]
	leaseID := id.live.leaseID
	s.mu.Unlock()
	if l != id.live || l.pid != id.pid || l.created != id.created || l.link == nil || l.link.p.Token() != id.token {
		return gone(api.CodeInstanceGone, i18n.T("the instance on port %d has exited or its identity has changed", "端口 %d 的实例已退出或身份已改变"), id.port)
	}
	if leaseID != "" && !s.leases.Active(leaseID) {
		return gone(api.CodeLeaseGone, i18n.T("the lease of port %d has expired or is closing", "端口 %d 的租约已到期或正在关闭"), id.port)
	}
	return nil
}

// newLeases creates the lease table. Closing goes through closeExpectedInstance (checks PID and creation time, so a new instance that reuses the port is not
// closed by mistake); when a lease turns to closing, the locks and queue entries of its instance are released.
func (s *server) newLeases() *lease.Table {
	return lease.New(lease.Config{
		Close: func(id lease.Ident, reason string, timeout time.Duration) (string, error) {
			res, err := s.closeExpectedInstance(id.Port, timeout, "lease closed: "+reason, &state.ReapPick{Port: id.Port, PID: id.PID, Created: id.Created})
			if err != nil {
				return "", err
			}
			return res.Closed, nil
		},
		OnClosing: func(id lease.Ident) {
			_ = s.store.Update(func(st *state.State) bool { return st.DropInstance(id.Port, id.PID, id.Created) })
			s.updateKeepDisplay()
		},
		Logf: s.logf,
	})
}

// stopLease closes a leased instance and returns its receipt (shared by both forms of /stop): 403 if the token does not match, 503 close_unconfirmed if not confirmed within timeout+6 seconds (retries continue in the background).
func (s *server) stopLease(ctx context.Context, id, token string, timeout time.Duration) (*api.StopResp, error) {
	r, err := s.leases.Stop(ctx, id, token, "stop", timeout)
	var u *lease.Unconfirmed
	switch {
	case errors.Is(err, lease.ErrForbidden):
		return nil, forbidden(i18n.T("the token does not match lease %s", "租约 %s 的凭据不符"), id)
	case errors.As(err, &u):
		return nil, &api.StatusError{Code: http.StatusServiceUnavailable, Kind: api.CodeCloseUnconfirmed, Msg: err.Error(), Attempts: u.Attempts, LastError: u.LastError}
	case err != nil:
		return nil, err
	}
	return &api.StopResp{LeaseID: r.LeaseID, Port: r.Port, PID: r.PID, Created: r.Created, Closed: r.Closed, ConfirmedAt: r.ConfirmedAt}, nil
}

// renewRoute renews a lease: it takes only the lease table lock, no snapshot and no BeginUse (renewing is not activity).
func (s *server) renewRoute(ctx context.Context, b []byte) (any, error) {
	var r api.RenewReq
	if err := api.Decode(b, &r); err != nil {
		return nil, err
	}
	if r.LeaseID == "" {
		return nil, api.BadRequest("%s", i18n.T("missing leaseId", "缺少 leaseId"))
	}
	switch err := s.leases.Renew(r.LeaseID, tokenOf(ctx)); {
	case errors.Is(err, lease.ErrForbidden):
		return nil, forbidden(i18n.T("the token does not match lease %s", "租约 %s 的凭据不符"), r.LeaseID)
	case errors.Is(err, lease.ErrGone):
		return nil, gone(api.CodeLeaseGone, i18n.T("lease %s is no longer valid (unknown, expired, closing or closed), please request a new one", "租约 %s 已失效（未知、已到期、正在关闭或已关闭），请重新申请"), r.LeaseID)
	case err != nil:
		return nil, err
	}
	return api.RenewResp{LeaseID: r.LeaseID, TTLMs: lease.TTL.Milliseconds()}, nil
}

// stopRoute is /stop: {leaseId} closes by lease; {port} passes the guard first, then a leased instance is handled like {leaseId} and any other is closed by port (checking PID and creation time).
func (s *server) stopRoute(ctx context.Context, b []byte) (any, error) {
	var r api.StopReq
	if err := api.Decode(b, &r); err != nil {
		return nil, err
	}
	if (r.LeaseID == "") == (r.Port == 0) {
		return nil, api.BadRequest("%s", i18n.T("give exactly one of leaseId and port", "leaseId 与 port 须给且只给一个"))
	}
	t, err := stopTimeout(r.TimeoutSec, lease.DefaultTimeout)
	if err != nil {
		return nil, err
	}
	if r.LeaseID != "" {
		return s.stopLease(ctx, r.LeaseID, tokenOf(ctx), t)
	}
	id := identOf(ctx)
	s.mu.Lock()
	leaseID := id.live.leaseID
	s.mu.Unlock()
	if leaseID != "" {
		return s.stopLease(ctx, leaseID, id.token, t)
	}
	res, err := s.closeExpectedInstance(r.Port, t, "stop", &state.ReapPick{Port: r.Port, PID: id.pid, Created: id.created})
	if err != nil {
		return nil, err
	}
	if res.PID == 0 {
		res.PID, res.Created = id.pid, id.created // the instance is no longer in the snapshot: the receipt names the one that was asked to close
	}
	return res, nil
}

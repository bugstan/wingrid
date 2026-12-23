package serve

// Locks (/lock, /unlock).

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/config"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/state"
)

// lockRoute is /lock: queue for the lock in FIFO order, blocking for at most waitSec. exactLive is checked every second (the instance verified by
// the guard is still there and its lease active). Every way out (failed check, canceled request, timeout, serve quitting, units mismatch, lock acquired)
// leaves the queue (defer LeaveQueue).
func (s *server) lockRoute(ctx context.Context, b []byte) (any, error) {
	var r api.LockReq
	if err := decodePort(b, &r); err != nil {
		return nil, err
	}
	name, capacity, wait, err := validLock(r, config.Current.RecordCapacity)
	if err != nil {
		return nil, err
	}
	id := identOf(ctx)
	owner := r.Owner
	if owner == "" {
		owner = fmt.Sprintf(i18n.T("port %d", "端口 %d"), r.Port)
		s.store.View(func(st *state.State) {
			if in := st.Get(r.Port); in != nil && in.PID == id.pid {
				owner = in.Owner
			}
		})
	}
	h := state.Holder{Port: r.Port, PID: id.pid, Created: id.created, Owner: owner, Units: r.Units}
	s.mu.Lock()
	leaseID := id.live.leaseID
	s.mu.Unlock()
	start := time.Now()
	defer func() { _ = s.store.Update(func(st *state.State) bool { st.LeaveQueue(name, r.Port); return true }) }()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := s.exactLive(id); err != nil {
			return nil, err
		}
		if s.lockProbe != nil {
			s.lockProbe()
		}
		// Check the session every round (every second while queued): rec is refused while the session is locked or the screen is off; the defer leaves the queue
		if err := recSessionError(name, s.session()); err != nil {
			return nil, err
		}
		var got, mismatch, closing bool
		var cur *state.Holder
		var pos int
		err := s.store.Update(func(st *state.State) bool {
			// Check under the state lock, together with acquiring, that the lease is still active: OnClosing drops the locks under the same lock, so a closing lease cannot get its lock back
			if leaseID != "" && !s.leases.Active(leaseID) {
				closing = true
				return false
			}
			if ls := st.Locks[name]; ls != nil {
				for _, held := range ls.Holders {
					if held.Port == h.Port && held.PID == h.PID && held.Created == h.Created && held.Units != h.Units {
						mismatch = true
						return false
					}
				}
			}
			got, cur, pos = st.AcquireUnits(name, h, nowMS(), capacity)
			return true
		})
		if err != nil {
			return nil, err
		}
		if closing {
			return nil, gone(api.CodeLeaseGone, i18n.T("the lease of port %d has expired or is closing", "端口 %d 的租约已到期或正在关闭"), r.Port)
		}
		if mismatch {
			return nil, api.Fail(http.StatusConflict, api.CodeUnitsMismatch, i18n.T("port %d already holds the %s lock with different units, release it first", "端口 %d 已用不同 units 持有 %s 锁，须先释放"), r.Port, name)
		}
		if got {
			s.logf("port %d (%s) acquired the %s lock", r.Port, owner, name)
			s.updateKeepDisplay()
			return api.LockResp{Lock: name, Units: cur.Units, Capacity: capacity, WaitedMs: time.Since(start).Milliseconds(), Holder: cur.Owner}, nil
		}
		if time.Since(start) >= wait {
			who := "?"
			if cur != nil {
				who = fmt.Sprintf(i18n.T("port %d (%s)", "端口 %d（%s）"), cur.Port, cur.Owner)
			}
			return nil, api.Fail(http.StatusConflict, api.CodeLockTimeout, i18n.T("timed out waiting for %s after %v: held by %s, position %d in the queue", "等 %s %v 超时：由 %s 持有，排在第 %d 位"), name, wait, who, pos)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-s.quit:
			return nil, api.Fail(http.StatusServiceUnavailable, api.CodeServeQuitting, "%s", i18n.T("serve is quitting", "serve 正在退出"))
		case <-tick.C:
		}
	}
}

// unlockRoute is /unlock: release the hold that matches port, PID and creation time; 409 not_held if this instance does not hold the lock.
func (s *server) unlockRoute(ctx context.Context, b []byte) (any, error) {
	var r api.UnlockReq
	if err := decodePort(b, &r); err != nil {
		return nil, err
	}
	name, err := state.LockName(r.Name)
	if err != nil {
		return nil, api.BadRequest("%v", err)
	}
	id := identOf(ctx)
	var units int
	var rerr error
	err = s.store.Update(func(st *state.State) bool {
		units, rerr = st.Release(name, r.Port, id.pid, id.created)
		return rerr == nil
	})
	if rerr != nil {
		return nil, api.Fail(http.StatusConflict, api.CodeNotHeld, "%v", rerr)
	}
	if err != nil {
		return nil, err
	}
	s.logf("port %d released the %s lock", r.Port, name)
	s.updateKeepDisplay()
	return api.UnlockResp{Lock: name, Released: true, Units: units}, nil
}

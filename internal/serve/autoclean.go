package serve

import (
	"fmt"
	"strconv"
	"time"

	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/lease"
	"github.com/bugstan/wingrid/internal/state"
)

func (s *server) setCleanup(c state.CleanupConfig) error {
	if err := c.Validate(); err != nil {
		return api.BadRequest("%v", err)
	}
	return s.store.Update(func(st *state.State) bool { st.Cleanup = c; return true })
}

// autoReap only handles instances held by the current serve; it does not use the check on Linux whether the owner is alive.
func (s *server) autoReap(sampledAt int64) {
	st := s.store.Copy()
	cfg := st.Cleanup
	for _, in := range st.Sorted() {
		if !in.AutoCleanupEligible() {
			continue
		}
		s.mu.Lock()
		live := s.live[in.Port]
		s.mu.Unlock()
		if live == nil || live.pid != in.PID || live.created != in.Created {
			continue
		}
		link := live.link
		if link == nil {
			continue
		}
		retired := false
		s.store.View(func(current *state.State) {
			reg := current.Get(in.Port)
			if !reg.AutoCleanupEligible() || reg.PID != in.PID || reg.Created != in.Created {
				return
			}
			a := current.Activity[strconv.Itoa(in.Port)]
			cfg := current.Cleanup
			if cfg.Mode == "blank" && (a == nil || a.CheckedAt != sampledAt) {
				return
			}
			at, _ := cleanupDecision(cfg, reg, a, recordingInstance(current, reg), link.p.Activity(), nowMS())
			if at == 0 || at > nowMS() {
				return
			}
			retired = link.p.RetireIfIdle(time.Now().Add(-time.Duration(cfg.Minutes) * time.Minute))
		})
		if !retired {
			continue
		}
		pick := state.ReapPick{Port: in.Port, PID: in.PID, Created: in.Created}
		s.mu.Lock()
		leaseID := live.leaseID
		s.mu.Unlock()
		go func() {
			why := fmt.Sprintf("auto-cleanup: no requests for %d minutes (%s)", cfg.Minutes, cfg.Mode) // for the log
			reason := fmt.Sprintf(i18n.T("auto-cleanup: no requests for %d minutes (%s)", "自动清理：%d 分钟无请求（%s）"), cfg.Minutes, cfg.Mode)
			if leaseID != "" {
				// A service lease (idleCleanup=true) is closed through the lease: single flight, retried per instance, and /stop{leaseId} can fetch the receipt idempotently
				done := s.leases.Done(leaseID)
				s.leases.Close(leaseID, why, lease.DefaultTimeout)
				select {
				case <-done:
					s.notify(state.Notice{Title: i18n.T("Instance cleaned up automatically", "已自动清理实例"), Text: fmt.Sprintf(i18n.T("Port %d: %s", "端口 %d：%s"), pick.Port, reason)})
				case <-time.After(lease.DefaultTimeout + 6*time.Second):
					s.logf("port %d: auto-cleanup (lease close) not confirmed yet, retrying in the background", pick.Port)
				}
				return
			}
			if _, err := s.closeExpectedInstance(pick.Port, 10*time.Second, why, &pick); err != nil {
				link.p.CancelRetire()
				s.logf("port %d: auto-cleanup failed: %v", pick.Port, err)
			} else {
				s.notify(state.Notice{Title: i18n.T("Instance cleaned up automatically", "已自动清理实例"), Text: fmt.Sprintf(i18n.T("Port %d: %s", "端口 %d：%s"), pick.Port, reason)})
			}
		}()
	}
}

// setKeep coordinates with auto-cleanup under the state lock: an instance whose cleanup has started can no longer be promised to be kept.
func (s *server) setKeep(port int, keep bool) error {
	return s.setKeepExpected(port, keep, nil)
}

// setKeepExpected sets keep; expected is the instance identity verified by the guard (nil for tray calls). It returns 410 when the instance is retiring, closing or has changed identity.
func (s *server) setKeepExpected(port int, keep bool, expected *instIdent) error {
	s.mu.Lock()
	live := s.live[port]
	s.mu.Unlock()
	if live == nil {
		return &api.StatusError{Code: 410, Kind: api.CodeInstanceGone, Msg: i18n.T("the instance is gone", "实例已失效")}
	}
	link := live.link
	if link == nil {
		return api.Conflict("%s", i18n.T("the instance connection is unavailable", "实例连接不可用"))
	}
	var result error
	err := s.store.Update(func(st *state.State) bool {
		in := st.Get(port)
		if in == nil || in.PID != live.pid || in.Created != live.created || (expected != nil && (in.PID != expected.pid || in.Created != expected.created)) {
			result = &api.StatusError{Code: 410, Kind: api.CodeInstanceGone, Msg: i18n.T("the instance is gone", "实例已失效")}
			return false
		}
		a := link.p.Activity()
		if a.Retiring || a.Unavailable {
			result = &api.StatusError{Code: 410, Kind: api.CodeInstanceGone, Msg: i18n.T("the instance is closing or gone", "实例正在关闭或已失效")}
			return false
		}
		in.Keep = keep
		return true
	})
	if err != nil {
		return err
	}
	return result
}

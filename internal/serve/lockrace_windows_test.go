package serve

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/cdpproxy"
	"github.com/bugstan/wingrid/internal/lease"
	"github.com/bugstan/wingrid/internal/state"
	"github.com/bugstan/wingrid/internal/syswatch"
)

// lockServer builds a server with in-memory state only: one instance with a service lease on port 9564 (no real process is touched). It returns the context as verified by the guard.
func lockServer(t *testing.T) (*server, context.Context, lease.Ident) {
	t.Helper()
	a, b := net.Pipe()
	t.Cleanup(func() { b.Close() })
	p, err := cdpproxy.Start(cdpproxy.Options{Listen: "127.0.0.1:0", Token: "owned", Up: cdpproxy.PipeUpstream(a)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	s := &server{live: map[int]*liveInst{}, quit: make(chan struct{}), store: newStore(t, func(uint32, int64) bool { return true })}
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	s.leases = lease.New(lease.Config{
		Close: func(lease.Ident, string, time.Duration) (string, error) { <-block; return "none", nil },
		OnClosing: func(id lease.Ident) {
			_ = s.store.Update(func(st *state.State) bool { return st.DropInstance(id.Port, id.PID, id.Created) })
		},
	})
	g := s.leases.Grant(9564, 41, 123, "owned")
	live := &liveInst{port: 9564, pid: 41, created: 123, link: &proxyLink{p: p}, leaseID: g.ID}
	s.live[9564] = live
	ctx := context.WithValue(context.Background(), identKey{}, &instIdent{port: 9564, pid: 41, created: 123, token: "owned", live: live})
	return s, ctx, g
}

func recHolders(s *server) int {
	n := 0
	s.store.View(func(st *state.State) {
		if ls := st.Locks["rec"]; ls != nil {
			n = len(ls.Holders)
		}
	})
	return n
}

// /lock must not acquire the lock for a request that is already canceled (checked at the start of the loop).
func TestLockCanceledRequestDoesNotAcquire(t *testing.T) {
	s, ctx, _ := lockServer(t)
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.lockRoute(ctx, []byte(`{"name":"rec","port":9564}`)); !errors.Is(err, context.Canceled) {
		t.Fatalf("a canceled request should return the cancellation: %v", err)
	}
	if n := recHolders(s); n != 0 {
		t.Fatalf("a canceled request should not hold the lock: %d holders", n)
	}
}

// The lease turns to closing after the check and before acquiring (OnClosing has already dropped the locks): this round must not get the lock back.
func TestLockNotReacquiredAfterLeaseClosing(t *testing.T) {
	s, ctx, g := lockServer(t)
	s.lockProbe = func() { s.leases.Close(g.ID, "test", time.Second) } // OnClosing runs synchronously
	_, err := s.lockRoute(ctx, []byte(`{"name":"rec","port":9564}`))
	var se *api.StatusError
	if !errors.As(err, &se) || se.Code != http.StatusGone || se.Kind != api.CodeLeaseGone {
		t.Fatalf("a closing lease should return 410 lease_gone: %v", err)
	}
	if n := recHolders(s); n != 0 {
		t.Fatalf("an instance that is closing should not hold the lock: %d holders", n)
	}
}

// /hold-all and /release-all validate the parameters before running: invalid ones change no instance.
func TestHoldAllValidatesBeforeRunning(t *testing.T) {
	s := &server{live: map[int]*liveInst{}, store: newStore(t, func(uint32, int64) bool { return true }), api: api.NewServer()}
	_ = s.store.Update(func(st *state.State) bool { st.Put(&state.Inst{Port: 9564, PID: 41, Created: 123}); return true })
	s.routes()
	addr := freeAddr(t)
	if err := s.api.Listen(addr); err != nil {
		t.Fatal(err)
	}
	defer s.api.Close()
	r, err := http.Post("http://"+addr+"/hold-all", "application/json", strings.NewReader(`{"x":1}`))
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != 400 {
		t.Fatalf("should be 400: %d", r.StatusCode)
	}
	s.store.View(func(st *state.State) {
		if st.Get(9564).Hold {
			t.Error("hold-all should not run with invalid parameters")
		}
	})
}

func freeAddr(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

// While the session is locked or the screen is off, /lock rec returns 409 session_locked at once and leaves neither a holder nor a queue entry; other locks work as usual.
func TestLockRecRejectedWhenSessionLocked(t *testing.T) {
	s, ctx, _ := lockServer(t)
	s.sys = &syswatch.Status{}
	s.sys.Set(syswatch.State{Locked: true})
	_, err := s.lockRoute(ctx, []byte(`{"name":"rec","port":9564}`))
	var se *api.StatusError
	if !errors.As(err, &se) || se.Code != http.StatusConflict || se.Kind != api.CodeSessionLocked {
		t.Fatalf("rec should return 409 session_locked while the session is locked: %v", err)
	}
	if n := recHolders(s); n != 0 {
		t.Fatalf("should not hold the lock: %d", n)
	}
	if _, err := s.lockRoute(ctx, []byte(`{"name":"site-65","port":9564}`)); err != nil {
		t.Fatalf("other locks are not affected by a locked session: %v", err)
	}
}

// The session is locked while waiting for rec: leave the queue and return 409 session_locked.
func TestLockRecQueuedLeavesOnSessionLock(t *testing.T) {
	s, ctx, _ := lockServer(t)
	s.sys = &syswatch.Status{}
	_ = s.store.Update(func(st *state.State) bool {
		st.AcquireUnits("rec", state.Holder{Port: 9565, PID: 99, Created: 1, Owner: "other agent"}, nowMS(), 2)
		return true
	})
	rounds := 0
	s.lockProbe = func() {
		rounds++
		if rounds == 2 { // queued in the first round, locked before the second
			s.sys.Set(syswatch.State{ScreenOff: true})
		}
	}
	_, err := s.lockRoute(ctx, []byte(`{"name":"rec","port":9564,"waitSec":10}`))
	var se *api.StatusError
	if !errors.As(err, &se) || se.Kind != api.CodeSessionLocked {
		t.Fatalf("a screen that turns off while queued should return 409 session_locked: %v", err)
	}
	s.store.View(func(st *state.State) {
		if ls := st.Locks["rec"]; ls == nil || len(ls.Queue) != 0 || len(ls.Holders) != 1 {
			t.Fatalf("should have left the queue with only the original holder remaining: %+v", ls)
		}
	})
}

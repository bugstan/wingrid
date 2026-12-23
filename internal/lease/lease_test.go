package lease

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// clock is a fake clock that is advanced by hand.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newClock() *clock { return &clock{t: time.Unix(1_790_000_000, 0)} }

// waitDone waits until the receipt is written (the close loop runs in a goroutine).
func waitDone(t *testing.T, tb *Table, id string) {
	t.Helper()
	select {
	case <-tb.Done(id):
	case <-time.After(2 * time.Second):
		t.Fatalf("no receipt written for lease %s", id)
	}
}

func TestLeasesExpireIndependently(t *testing.T) {
	c := newClock()
	var closed sync.Map
	tb := New(Config{Now: c.Now, Close: func(id Ident, _ string, _ time.Duration) (string, error) {
		closed.Store(id.ID, true)
		return "normal", nil
	}})
	a := tb.Grant(9533, 1, 11, "ta")
	b := tb.Grant(9534, 2, 22, "tb")
	c.Add(30 * time.Second)
	if err := tb.Renew(a.ID, "ta"); err != nil {
		t.Fatal(err)
	}
	c.Add(31 * time.Second) // b is not renewed and expires after 60 seconds; a was renewed, which only extends a
	tb.Tick()
	waitDone(t, tb, b.ID)
	if _, ok := closed.Load(a.ID); ok || !tb.Active(a.ID) {
		t.Fatal("a renewed lease must not expire with another one")
	}
	if err := tb.Renew(b.ID, "tb"); !errors.Is(err, ErrGone) {
		t.Fatalf("renewing a closed lease should give Gone: %v", err)
	}
	c.Add(29 * time.Second) // 60 seconds after the renewal of a
	tb.Tick()
	waitDone(t, tb, a.ID)
	r, err := tb.Stop(context.Background(), a.ID, "ta", "stop", time.Second)
	if err != nil || r.Closed != "normal" || r.PID != 1 || r.Created != 11 || r.Port != 9533 || r.LeaseID != a.ID || r.ConfirmedAt == 0 {
		t.Fatalf("receipt of the close on expiry: %+v %v", r, err)
	}
}

func TestRenewRules(t *testing.T) {
	c := newClock()
	block := make(chan struct{})
	tb := New(Config{Now: c.Now, Close: func(Ident, string, time.Duration) (string, error) {
		<-block
		return "normal", nil
	}})
	defer close(block)
	if err := tb.Renew("lease-unknown", "x"); !errors.Is(err, ErrGone) {
		t.Fatalf("unknown lease: %v", err)
	}
	a := tb.Grant(9533, 1, 11, "ta")
	if err := tb.Renew(a.ID, "wrong"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("wrong token: %v", err)
	}
	c.Add(TTL) // expired but not checked yet: cannot be revived
	if err := tb.Renew(a.ID, "ta"); !errors.Is(err, ErrGone) {
		t.Fatalf("an expired lease cannot be revived: %v", err)
	}
	b := tb.Grant(9534, 2, 22, "tb")
	tb.Close(b.ID, "test", time.Second) // closing
	if v, _ := tb.View(b.ID); v.State != Closing {
		t.Fatalf("should be closing: %+v", v)
	}
	if err := tb.Renew(b.ID, "tb"); !errors.Is(err, ErrGone) {
		t.Fatalf("renewing while closing: %v", err)
	}
}

func TestConcurrentStopRunsSingleLoop(t *testing.T) {
	var calls, closing atomic.Int32
	release := make(chan struct{})
	tb := New(Config{
		Close: func(Ident, string, time.Duration) (string, error) {
			calls.Add(1)
			<-release
			return "forced", nil
		},
		OnClosing: func(Ident) { closing.Add(1) },
	})
	a := tb.Grant(9533, 1, 11, "ta")
	var wg sync.WaitGroup
	got := make([]Receipt, 8)
	for i := range got {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := tb.Stop(context.Background(), a.ID, "ta", "stop", 5*time.Second)
			if err != nil {
				t.Error(err)
			}
			got[i] = r
		}()
	}
	tb.Close(a.ID, "idle cleanup", DefaultTimeout)
	time.Sleep(50 * time.Millisecond)
	if n := calls.Load(); n != 1 {
		t.Fatalf("concurrent closes should have a single loop calling the close function: %d", n)
	}
	close(release)
	wg.Wait()
	for _, r := range got {
		if r != got[0] || r.Closed != "forced" {
			t.Fatalf("all Stop calls should get the same receipt: %+v vs %+v", r, got[0])
		}
	}
	if closing.Load() != 1 {
		t.Fatalf("OnClosing should be called once: %d", closing.Load())
	}
}

func TestCloseRetryBackoff(t *testing.T) {
	var delays []time.Duration
	done := make(chan struct{})
	tb := New(Config{
		Close: func(Ident, string, time.Duration) (string, error) {
			return "", errors.New("exit not confirmed after the forced kill")
		},
		Sleep: func(d time.Duration, _ <-chan struct{}) bool {
			delays = append(delays, d)
			if len(delays) == 7 {
				close(done)
				return false
			}
			return true
		},
	})
	a := tb.Grant(9533, 1, 11, "ta")
	tb.Close(a.ID, "test", time.Second)
	<-done
	want := []time.Duration{1, 2, 4, 8, 16, 30, 30}
	for i, d := range want {
		if delays[i] != d*time.Second {
			t.Fatalf("backoff should double from 1 to at most 30 seconds: %v", delays)
		}
	}
	time.Sleep(20 * time.Millisecond)
	if v, _ := tb.View(a.ID); v.State != Closing || v.CloseAttempts != 7 || v.LastCloseError == "" {
		t.Fatalf("the view should have the number of attempts and the last error: %+v", v)
	}
}

// After the port is reused the close function reports a conflict; once the exit watcher has written the receipt, the loop does not call the close function again (it would hit the new instance).
func TestNoCloseAfterReceipt(t *testing.T) {
	var calls atomic.Int32
	var tb *Table
	var id Ident
	tb = New(Config{
		Close: func(Ident, string, time.Duration) (string, error) {
			calls.Add(1)
			return "", errors.New("port 9533 is not the instance in the reap plan anymore, skipped")
		},
		Sleep: func(time.Duration, <-chan struct{}) bool {
			tb.Finish(id.ID, "already-exited") // the exit watcher reports during the wait
			return true
		},
	})
	id = tb.Grant(9533, 1, 11, "ta")
	r, err := tb.Stop(context.Background(), id.ID, "ta", "stop", time.Second)
	if err != nil || r.Closed != "already-exited" {
		t.Fatalf("%+v %v", r, err)
	}
	time.Sleep(20 * time.Millisecond)
	if calls.Load() != 1 {
		t.Fatalf("must not call the close function once there is a receipt: %d", calls.Load())
	}
}

// none is no evidence: no receipt is written, the exit watcher decides.
func TestNoneIsNotEvidence(t *testing.T) {
	var tb *Table
	var id Ident
	slept := make(chan struct{}, 10)
	gate := make(chan struct{})
	tb = New(Config{
		Close: func(Ident, string, time.Duration) (string, error) { return "none", nil },
		Sleep: func(time.Duration, <-chan struct{}) bool { slept <- struct{}{}; <-gate; return true },
	})
	id = tb.Grant(9533, 1, 11, "ta")
	tb.Close(id.ID, "test", time.Second)
	<-slept
	if v, _ := tb.View(id.ID); v.State != Closing {
		t.Fatalf("none must not write a receipt: %+v", v)
	}
	tb.Finish(id.ID, "already-exited")
	close(gate)
	waitDone(t, tb, id.ID)
	if r, _ := tb.Stop(context.Background(), id.ID, "ta", "stop", time.Second); r.Closed != "already-exited" {
		t.Fatalf("the receipt should come from the exit watcher: %+v", r)
	}
}

// The first receipt wins: the real mode confirmed by the closing side is not overwritten by a later exit report, and vice versa.
func TestReceiptFirstWins(t *testing.T) {
	tb := New(Config{Close: func(Ident, string, time.Duration) (string, error) { return "none", nil }})
	a := tb.Grant(9533, 1, 11, "ta")
	tb.Finish(a.ID, "normal")
	if r, _ := tb.Finish(a.ID, "already-exited"); r.Closed != "normal" {
		t.Fatalf("the receipt of the closing side must not be overwritten: %+v", r)
	}
	b := tb.Grant(9534, 2, 22, "tb")
	tb.Finish(b.ID, "already-exited")
	if r, _ := tb.Finish(b.ID, "forced"); r.Closed != "already-exited" {
		t.Fatalf("the existing receipt should be kept: %+v", r)
	}
	if _, ok := tb.Finish("lease-unknown", "normal"); ok {
		t.Fatal("must not write a receipt for an unknown lease")
	}
}

func TestReceiptKeptOneHour(t *testing.T) {
	c := newClock()
	tb := New(Config{Now: c.Now, Close: func(Ident, string, time.Duration) (string, error) { return "normal", nil }})
	a := tb.Grant(9533, 1, 11, "ta")
	r1, err := tb.Stop(context.Background(), a.ID, "ta", "stop", 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	c.Add(ReceiptKeep - time.Second)
	tb.Tick()
	r2, _ := tb.Stop(context.Background(), a.ID, "ta", "stop", 5*time.Second)
	if r1 != r2 {
		t.Fatalf("repeated Stop calls while the receipt is kept should return the same one: %+v %+v", r1, r2)
	}
	if _, err := tb.Stop(context.Background(), a.ID, "wrong", "stop", time.Second); !errors.Is(err, ErrForbidden) {
		t.Fatalf("wrong token: %v", err)
	}
	c.Add(time.Second)
	tb.Tick()
	r3, err := tb.Stop(context.Background(), a.ID, "anything", "stop", time.Second)
	if err != nil || r3 != (Receipt{LeaseID: a.ID, Closed: "unknown"}) {
		t.Fatalf("should be unknown after 1 hour: %+v %v", r3, err)
	}
	if err := tb.Renew(a.ID, "ta"); !errors.Is(err, ErrGone) {
		t.Fatalf("renewing after the record is deleted should give Gone: %v", err)
	}
}

func TestStopUnconfirmedAndCancel(t *testing.T) {
	old := stopExtra
	stopExtra = 30 * time.Millisecond
	defer func() { stopExtra = old }()
	gate := make(chan struct{})
	tb := New(Config{
		Close: func(Ident, string, time.Duration) (string, error) {
			return "", errors.New("opening the process failed")
		},
		Sleep: func(time.Duration, <-chan struct{}) bool { <-gate; return false },
	})
	defer close(gate)
	a := tb.Grant(9533, 1, 11, "ta")
	_, err := tb.Stop(context.Background(), a.ID, "ta", "stop", 0)
	var u *Unconfirmed
	if !errors.As(err, &u) || u.Attempts != 1 || u.LastError != "opening the process failed" {
		t.Fatalf("should be an unconfirmed close: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := tb.Stop(ctx, a.ID, "ta", "stop", time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceling the request should only end the wait: %v", err)
	}
	if v, _ := tb.View(a.ID); v.State != Closing {
		t.Fatalf("canceling the request must not cancel the close: %+v", v)
	}
}

// If another initiator (with a longer timeout) already runs the close loop, a /stop with a short timeout must still wait for one complete attempt of it.
func TestStopWaitsForRunningAttempt(t *testing.T) {
	old := stopExtra
	stopExtra = 30 * time.Millisecond
	defer func() { stopExtra = old }()
	tb := New(Config{Close: func(Ident, string, time.Duration) (string, error) {
		time.Sleep(300 * time.Millisecond) // one attempt takes less than the loop timeout (1 second)
		return "normal", nil
	}})
	a := tb.Grant(9533, 1, 11, "ta")
	tb.Close(a.ID, "expired", time.Second)
	r, err := tb.Stop(context.Background(), a.ID, "ta", "stop", 0)
	if err != nil || r.Closed != "normal" {
		t.Fatalf("should wait for the receipt of this attempt of the loop: %+v %v", r, err)
	}
}

// The state of a view is only active / closing; once the receipt is written (closed) the view reports closing.
func TestViewStateActiveOrClosing(t *testing.T) {
	tb := New(Config{Close: func(Ident, string, time.Duration) (string, error) { return "none", nil }})
	a := tb.Grant(9533, 1, 11, "ta")
	if v, _ := tb.View(a.ID); v.State != Active {
		t.Fatalf("%+v", v)
	}
	tb.Finish(a.ID, "already-exited")
	if v, ok := tb.View(a.ID); !ok || v.State != Closing {
		t.Fatalf("the view should be closing once there is a receipt: %+v %v", v, ok)
	}
}

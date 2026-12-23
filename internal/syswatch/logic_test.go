package syswatch

import (
	"context"
	"testing"
	"time"
)

var t0 = time.Date(2026, 9, 29, 12, 0, 0, 0, time.UTC)

// Only a lock is reported: unlock, remote connection, logon, logoff and so on are not.
func TestTrackerSession(t *testing.T) {
	tr := newTracker()
	if ev, ok := tr.session(wtsSessionLock, t0); !ok || ev.Kind != KindLock {
		t.Fatalf("lock: %v %v", ev, ok)
	}
	for _, code := range []uint32{1, 2, 3, 4, 5, 6, 8, 9} {
		if ev, ok := tr.session(code, t0); ok {
			t.Errorf("code %d should not send an event: %v", code, ev)
		}
	}
}

// Reported only when the screen turns off: the initial state on registration (even when off), on, dimmed and repeats are not.
func TestTrackerDisplayState(t *testing.T) {
	for _, c := range []struct {
		name  string
		steps []uint32
		want  []bool
	}{
		{"starting on", []uint32{displayStateOn, displayStateOn, displayStateDimmed, displayStateOff, displayStateOff, 7, displayStateOn, displayStateOff},
			[]bool{false, false, false, true, false, false, false, true}},
		{"initially off", []uint32{displayStateOff, displayStateOn, displayStateOff}, []bool{false, false, true}},
	} {
		tr := newTracker()
		for i, st := range c.steps {
			ev, ok := tr.displayState(st, t0)
			if ok != c.want[i] || ok && ev.Kind != KindDisplayOff {
				t.Errorf("%s step %d (state %d): got %v %v, want event %v", c.name, i, st, ev, ok, c.want[i])
			}
		}
	}
}

func TestQueueOrderAndClose(t *testing.T) {
	q := newQueue(context.Background())
	const n = 1000 // far beyond the channel buffer: push must not block
	for i := range n {
		q.push(Event{Kind: KindLock, Detail: string(rune('a' + i%26))})
	}
	q.close()
	q.push(Event{Kind: KindDisplayOff}) // dropped after close
	got := 0
	for ev := range q.out {
		if want := string(rune('a' + got%26)); ev.Detail != want || ev.Kind != KindLock {
			t.Fatalf("event %d out of order: %v", got, ev)
		}
		got++
	}
	if got != n {
		t.Fatalf("got %d events, want %d", got, n)
	}
}

func TestQueueCancelWithoutReader(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	q := newQueue(ctx)
	for range 100 {
		q.push(Event{Kind: KindLock})
	}
	cancel()
	q.close()
	// Nobody reads: after cancel the forwarding goroutine should drop the remaining events and close the channel
	deadline := time.After(2 * time.Second)
	for {
		select {
		case _, ok := <-q.out:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("the channel was not closed after cancel")
		}
	}
}

// Live session state: lock / unlock notifications update the lock state (unlock sends no event); a session already
// locked when serve starts comes from the initial query, without an event.
func TestTrackerSessionState(t *testing.T) {
	tr := newTracker()
	if st := tr.state(); st.Locked || st.ScreenOff {
		t.Fatalf("should start unlocked with the screen on: %+v", st)
	}
	tr.session(wtsSessionLock, t0)
	if !tr.state().Locked {
		t.Fatal("should be locked after the lock notification")
	}
	if ev, ok := tr.session(wtsSessionUnlock, t0); ok {
		t.Fatalf("unlock should not send an event: %v", ev)
	}
	if tr.state().Locked {
		t.Fatal("should be unlocked after the unlock notification")
	}
	// Locked before startup: the initial query says locked, it stays locked until the unlock, and no lock event is sent afterwards
	tr = newTracker()
	tr.initialLock(true)
	if !tr.state().Locked {
		t.Fatal("should be locked when the initial query says locked")
	}
	for _, code := range []uint32{1, 2, 3, 4, 5, 6, 9} {
		tr.session(code, t0)
	}
	if !tr.state().Locked {
		t.Fatal("other session notifications should not change the lock state")
	}
	tr.session(wtsSessionUnlock, t0)
	if tr.state().Locked {
		t.Fatal("should be unlocked after the unlock")
	}
}

// Screen off state: the initial state on registration is the current state (initially off counts as off); dimmed is not off.
func TestTrackerScreenOffState(t *testing.T) {
	tr := newTracker()
	tr.displayState(displayStateOff, t0)
	if !tr.state().ScreenOff {
		t.Fatal("off at registration should count as screen off")
	}
	tr.displayState(displayStateDimmed, t0)
	if tr.state().ScreenOff {
		t.Fatal("dimmed does not count as screen off")
	}
	tr.displayState(displayStateOff, t0)
	tr.displayState(displayStateOn, t0)
	if tr.state().ScreenOff {
		t.Fatal("should not be off after the screen turned on")
	}
}

// Interpreting the initial query: SessionFlags of WTSINFOEXW level 1, WTS_SESSIONSTATE_LOCK=0 is locked, UNLOCK=1 is
// unlocked, anything else cannot be read.
func TestLockedFromSessionFlags(t *testing.T) {
	for _, c := range []struct {
		level uint32
		flags int32
		want  bool
		err   bool
	}{{1, 0, true, false}, {1, 1, false, false}, {1, -1, false, true}, {2, 0, false, true}} {
		got, err := lockedFromSessionFlags(c.level, c.flags)
		if got != c.want || (err != nil) != c.err {
			t.Errorf("level=%d flags=%d: got %v %v, want %v error=%v", c.level, c.flags, got, err, c.want, c.err)
		}
	}
}

// Concurrent use of Status: the message thread writes, serve reads.
func TestStatusConcurrent(t *testing.T) {
	var s Status
	done := make(chan struct{})
	go func() {
		for i := range 1000 {
			s.Set(State{Locked: i%2 == 0})
		}
		close(done)
	}()
	for range 1000 {
		_ = s.Get()
	}
	<-done
	if s.Get().Locked {
		t.Fatal("the last write was unlocked")
	}
}

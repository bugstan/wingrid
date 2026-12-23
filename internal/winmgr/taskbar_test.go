package winmgr

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// Without a stuck call, concurrent calls run normally (several windows placed at the same time, each re-registering
// its taskbar button).
func TestLockedCallConcurrent(t *testing.T) {
	var c lockedCall
	errs := make(chan error, 3)
	for range 3 {
		go func() {
			errs <- c.run(func() error { time.Sleep(30 * time.Millisecond); return nil }, time.Second, errors.New("timeout"))
		}()
	}
	for range 3 {
		if err := <-errs; err != nil {
			t.Errorf("concurrent calls should all succeed: %v", err)
		}
	}
}

// After RefreshTaskbarButton timed out, the COM call is still stuck on its locked thread (Explorer is not
// responding): further calls must not each get another locked thread stuck, but fail at once until the earlier one
// has returned; after the stuck call returned, things work normally again.
func TestLockedCallNoPileUp(t *testing.T) {
	var c lockedCall
	var started atomic.Int32
	release := make(chan struct{})
	stuck := func() error { started.Add(1); <-release; return nil }
	errTimeout := errors.New("timeout")
	for range 3 {
		if err := c.run(stuck, 20*time.Millisecond, errTimeout); err == nil {
			t.Fatal("a stuck call should return an error")
		}
	}
	time.Sleep(20 * time.Millisecond)
	if n := started.Load(); n != 1 {
		t.Errorf("%d locked threads started while stuck, want only 1", n)
	}
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for {
		err := c.run(func() error { return nil }, time.Second, errTimeout)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("should recover after the stuck call returned: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

package winmgr

// Runs a call with a timeout on a separate locked thread (platform independent; the COM calls for the taskbar button
// are in taskbar_windows.go).

import (
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bugstan/wingrid/internal/i18n"
)

// errCallBusy is returned while an earlier call has timed out and still not returned.
var errCallBusy = i18n.Error("an earlier call timed out and has still not returned (the other side is not responding), skipped this time", "之前的调用超时后仍未返回（对方无响应），这次跳过")

// lockedCall runs calls on goroutines locked to their own OS thread. While a timed-out call is still stuck, further
// calls return errCallBusy at once instead of each getting another locked thread stuck (otherwise every call would
// leak an OS thread while the other side is not responding); without a stuck call, calls can run concurrently.
type lockedCall struct {
	stuck atomic.Int32 // number of calls that timed out and have not returned yet
}

// run executes fn on a new locked thread and waits at most timeout; it returns errTimeout on a timeout and
// errCallBusy while a call is stuck.
func (c *lockedCall) run(fn func() error, timeout time.Duration, errTimeout error) error {
	if c.stuck.Load() > 0 {
		return errCallBusy
	}
	var mu sync.Mutex
	finished, timedOut := false, false
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		err := fn()
		mu.Lock()
		finished = true
		if timedOut {
			c.stuck.Add(-1)
		}
		mu.Unlock()
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(timeout):
		mu.Lock()
		if !finished {
			timedOut = true
			c.stuck.Add(1)
		}
		mu.Unlock()
		return errTimeout
	}
}

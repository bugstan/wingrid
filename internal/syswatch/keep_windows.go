package syswatch

import (
	"fmt"
	"runtime"
	"sync"

	"github.com/bugstan/wingrid/internal/i18n"
)

var procSetThreadExecutionState = modKernel32.NewProc("SetThreadExecutionState")

const (
	esSystemRequired  = 0x00000001
	esDisplayRequired = 0x00000002
	esContinuous      = 0x80000000
)

type keepReq struct {
	on    bool
	reply chan error
}

var (
	keepOnce sync.Once
	keepCh   chan keepReq
)

// KeepDisplayOn requests (on=true) or withdraws (on=false) keeping the display and the system awake.
// SetThreadExecutionState applies per thread and ends with the thread, so a permanent dedicated OS thread holds the
// state; callers may use any goroutine, and repeated on / off calls have no side effects.
func KeepDisplayOn(on bool) error {
	keepOnce.Do(func() {
		keepCh = make(chan keepReq)
		go func() {
			runtime.LockOSThread() // never unlocked: this thread exists only to hold the execution state
			for r := range keepCh {
				flags := uintptr(esContinuous)
				if r.on {
					flags |= esDisplayRequired | esSystemRequired
				}
				prev, _, err := procSetThreadExecutionState.Call(flags)
				if prev == 0 {
					r.reply <- fmt.Errorf(i18n.T("SetThreadExecutionState(0x%X): %v", "SetThreadExecutionState(0x%X)：%v"), flags, err)
				} else {
					r.reply <- nil
				}
			}
		}()
	})
	reply := make(chan error, 1)
	keepCh <- keepReq{on: on, reply: reply}
	return <-reply
}

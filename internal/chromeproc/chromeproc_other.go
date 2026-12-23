//go:build !windows && !(darwin && cgo)

package chromeproc

// Stubs for unsupported systems; the list of functions is what a port to a new system has to implement.

import (
	"io"
	"time"

	"github.com/bugstan/wingrid/internal/i18n"
)

var errUnsupported = i18n.Error("starting Chrome is not supported on this system", "启动 Chrome 不支持这个系统")

// Process is a Chrome main process.
type Process struct {
	PID     uint32
	Created int64
	Pipe    io.ReadWriteCloser // CDP channel (messages separated by \x00); nil for an existing process opened with Open
}

// Launch starts Chrome without activating it and sets up the CDP pipe.
func Launch(opt LaunchOptions) (*Process, error) { return nil, errUnsupported }

// Open opens an existing process by PID; it returns ErrGone if the process does not exist.
func Open(pid uint32) (*Process, error) { return nil, errUnsupported }

// Wait waits for the process to exit; timeout < 0 waits forever. It returns whether the process has exited and the exit code.
func (p *Process) Wait(timeout time.Duration) (exited bool, code uint32) { return true, 0 }

// Terminate forcibly ends the process.
func (p *Process) Terminate(code uint32) error { return errUnsupported }

// Close closes the CDP pipe and releases the process handle without waiting or terminating.
func (p *Process) Close() error { return nil }

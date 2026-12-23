//go:build cgo

package chromeproc

// macOS. A Chrome that opens a window by itself at startup activates its app, whatever way it is started. So it is started without a window
// (--no-startup-window), and Launch creates the window over the CDP pipe with background: true, which was measured not to activate it
// (macOS 26 with Chrome 159). Such a window is a normal one with a tab strip; there is no way to open an app window like this.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/mac"
)

// windowTimeout limits the time from the start of Chrome until its window exists.
const windowTimeout = 30 * time.Second

// Process is a Chrome main process.
type Process struct {
	PID     uint32
	Created int64
	Pipe    io.ReadWriteCloser // CDP channel (messages separated by \x00); nil for an existing process opened with Open

	exited chan struct{} // closed after the exit of a process started by Launch; nil for Open
	code   uint32        // exit code, written before exited is closed
}

// FindChrome returns the path of the Chrome executable.
func FindChrome() (string, error) {
	const app = "Google Chrome.app/Contents/MacOS/Google Chrome"
	paths := []string{ChromePath}
	if ChromePath == "" {
		home, _ := os.UserHomeDir()
		paths = []string{"/Applications/" + app, filepath.Join(home, "Applications", app)}
	}
	for _, p := range paths {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p, nil
		}
	}
	return "", fmt.Errorf(i18n.T("Chrome not found: %s", "没有找到 Chrome：%s"), paths[0])
}

// args returns the arguments. The mock keychain keeps macOS from asking for access to the login keychain, a dialog that would take the
// foreground; saved passwords and cookies in the profiles of the instances are therefore not protected by the keychain.
func args(exe string, opt LaunchOptions) []string {
	argv := []string{exe, "--remote-debugging-pipe", "--user-data-dir=" + opt.UserDataDir, "--no-startup-window", "--no-default-browser-check", "--use-mock-keychain"}
	argv = append(argv, BaseFlags()...)
	return append(argv, opt.ExtraArgs...)
}

// Launch starts Chrome without activating it, sets up the CDP pipe and creates the window at opt.Bounds.
func Launch(opt LaunchOptions) (*Process, error) {
	exe, err := FindChrome()
	if err != nil {
		return nil, err
	}
	chromeIn, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	r, chromeOut, err := os.Pipe()
	if err != nil {
		chromeIn.Close()
		w.Close()
		return nil, err
	}
	cmd := exec.Command(exe)
	cmd.Args = args(exe, opt)
	cmd.ExtraFiles = []*os.File{chromeIn, chromeOut} // descriptors 3 and 4
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err = cmd.Start()
	chromeIn.Close()
	chromeOut.Close()
	if err != nil {
		w.Close()
		r.Close()
		return nil, err
	}
	pipe := &pipe{r: r, w: w}
	p := &Process{PID: uint32(cmd.Process.Pid), Pipe: pipe, exited: make(chan struct{})}
	if info, ok := mac.ProcInfo(p.PID); ok {
		p.Created = info.Created
	}
	go func() {
		_ = cmd.Wait()
		p.code = uint32(cmd.ProcessState.ExitCode())
		close(p.exited)
	}()
	if err := pipe.createWindow(opt); err != nil {
		_ = p.Terminate(1)
		p.Wait(5 * time.Second)
		p.Close()
		return nil, err
	}
	return p, nil
}

// Open opens an existing process by PID; it returns ErrGone if the process does not exist.
func Open(pid uint32) (*Process, error) {
	info, ok := mac.ProcInfo(pid)
	if !ok {
		return nil, ErrGone
	}
	return &Process{PID: pid, Created: info.Created}, nil
}

// alive reports whether the process still exists (and its PID was not reused).
func (p *Process) alive() bool {
	info, ok := mac.ProcInfo(p.PID)
	return ok && info.Created == p.Created
}

// Wait waits for the process to exit; timeout < 0 waits forever. It returns whether the process has exited and the exit code (0 for a
// process opened with Open).
func (p *Process) Wait(timeout time.Duration) (exited bool, code uint32) {
	var expired <-chan time.Time
	if timeout >= 0 {
		t := time.NewTimer(timeout)
		defer t.Stop()
		expired = t.C
	}
	if p.exited != nil {
		select {
		case <-p.exited:
			return true, p.code
		default:
		}
		select {
		case <-p.exited:
			return true, p.code
		case <-expired:
			return false, 0
		}
	}
	for {
		if !p.alive() {
			return true, 0
		}
		select {
		case <-expired:
			return !p.alive(), 0
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// Terminate forcibly ends the process.
func (p *Process) Terminate(code uint32) error {
	if !p.alive() {
		return nil
	}
	return syscall.Kill(int(p.PID), syscall.SIGKILL)
}

// Close closes the CDP pipe without waiting or terminating. Chrome exits normally when the pipe is closed.
func (p *Process) Close() error {
	if p.Pipe != nil {
		return p.Pipe.Close()
	}
	return nil
}

// pipe holds our two pipe ends (reading Chrome's output, writing to Chrome).
type pipe struct {
	r, w *os.File
	rest []byte // read by createWindow beyond its last response
	once sync.Once
}

func (p *pipe) Read(b []byte) (int, error) {
	if len(p.rest) > 0 {
		n := copy(b, p.rest)
		p.rest = p.rest[n:]
		return n, nil
	}
	return p.r.Read(b)
}

func (p *pipe) Write(b []byte) (int, error) { return p.w.Write(b) }

// Close closes the write end first (Chrome closes the browser when it reads EOF), then the read end.
func (p *pipe) Close() error {
	p.once.Do(func() {
		p.w.Close()
		p.r.Close()
	})
	return nil
}

// createWindow creates the window of the instance, before the pipe is handed over. While the profile is still loading, Chrome answers with an
// error, so it is repeated.
func (p *pipe) createWindow(opt LaunchOptions) error {
	params := map[string]any{"url": "about:blank", "newWindow": true, "background": true}
	if b := opt.Bounds; b.W > 0 && b.H > 0 {
		params["left"], params["top"], params["width"], params["height"] = b.X, b.Y, b.W, b.H
	}
	end := time.Now().Add(windowTimeout)
	_ = p.r.SetReadDeadline(end)
	defer p.r.SetReadDeadline(time.Time{})
	last := errors.New(i18n.T("no answer from the browser", "浏览器没有应答"))
	for id := 1; time.Now().Before(end); id++ {
		msg, _ := json.Marshal(map[string]any{"id": id, "method": "Target.createTarget", "params": params})
		if _, err := p.w.Write(append(msg, 0)); err != nil {
			return err
		}
		reply, err := p.response(id)
		if err != nil {
			return fmt.Errorf(i18n.T("no window was created: %w", "没有建出窗口：%w"), errors.Join(last, err))
		}
		if reply == "" {
			return nil
		}
		last = errors.New(reply)
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf(i18n.T("no window was created: %w", "没有建出窗口：%w"), last)
}

// response reads until the response to command id and returns its error message (empty if it succeeded).
func (p *pipe) response(id int) (string, error) {
	buf := make([]byte, 64<<10)
	for {
		for {
			i := bytes.IndexByte(p.rest, 0)
			if i < 0 {
				break
			}
			var m struct {
				ID    int
				Error *struct{ Message string }
			}
			err := json.Unmarshal(p.rest[:i], &m)
			p.rest = p.rest[i+1:]
			switch {
			case err != nil:
				return "", err
			case m.ID == id && m.Error != nil:
				return m.Error.Message, nil
			case m.ID == id:
				return "", nil
			}
		}
		n, err := p.r.Read(buf)
		if err != nil {
			return "", err
		}
		p.rest = append(p.rest, buf[:n]...)
	}
}

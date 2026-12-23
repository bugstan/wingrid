package chromeproc

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/winmgr"
)

var (
	kernel32                                   = syscall.NewLazyDLL("kernel32.dll")
	pCreateProcessW                            = kernel32.NewProc("CreateProcessW")
	pInitializeProcThreadAttributeList         = kernel32.NewProc("InitializeProcThreadAttributeList")
	pUpdateProcThreadAttribute                 = kernel32.NewProc("UpdateProcThreadAttribute")
	pDeleteProcThreadAttributeList             = kernel32.NewProc("DeleteProcThreadAttributeList")
	pSetHandleInformation                      = kernel32.NewProc("SetHandleInformation")
	procThreadAttributeHandleList      uintptr = 0x20002 // PROC_THREAD_ATTRIBUTE_HANDLE_LIST

	user32 = syscall.NewLazyDLL("user32.dll")

	pLockSetForegroundWindow  = user32.NewProc("LockSetForegroundWindow")
	pEnumWindows              = user32.NewProc("EnumWindows")
	pIsWindowVisible          = user32.NewProc("IsWindowVisible")
	pGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
)

// ForegroundHold is how long foreground changes stay locked after Chrome's top-level window appears.
var ForegroundHold = time.Second

// Count of foreground locks: with several concurrent Launch calls only the first locks and only the last unlocks.
var (
	fgMu     sync.Mutex
	fgHolds  int
	fgLocked bool
)

// holdForeground uses LockSetForegroundWindow to keep other processes from calling SetForegroundWindow and returns the unlock function.
// Chrome activates its own window at startup (SW_SHOWNOACTIVATE in STARTUPINFO has no effect on it) and can take the foreground when the user
// has been idle longer than the foreground lock timeout or when this process was started by the foreground process; with the lock it cannot
// (measured: Notepad keeps the foreground). If this process may not set the foreground, locking fails, but then Chrome cannot take it either
// and no lock is needed. The system unlocks automatically when the user presses Alt or clicks, so the user is not affected.
func holdForeground() func() {
	fgMu.Lock()
	if fgHolds == 0 {
		r, _, _ := pLockSetForegroundWindow.Call(1) // LSFW_LOCK
		fgLocked = r != 0
	}
	fgHolds++
	fgMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			fgMu.Lock()
			defer fgMu.Unlock()
			if fgHolds--; fgHolds == 0 && fgLocked {
				pLockSetForegroundWindow.Call(2) // LSFW_UNLOCK
				fgLocked = false
			}
		})
	}
}

// The enumeration callback is created only once: syscall.NewCallback registers every closure separately, allows about 2000 per process and
// never frees them. A new closure per call (about a dozen polls for each Chrome started) would sooner or later exhaust them and make the
// long-running serve panic. Parameters are passed in package variables, serialized by visMu.
var (
	visMu    sync.Mutex
	visPID   uint32
	visFound bool
	visCB    = syscall.NewCallback(func(h, _ uintptr) uintptr {
		var p uint32
		pGetWindowThreadProcessId.Call(h, uintptr(unsafe.Pointer(&p)))
		if p == visPID {
			if v, _, _ := pIsWindowVisible.Call(h); v != 0 {
				visFound = true
				return 0
			}
		}
		return 1
	})
)

// hasVisibleWindow reports whether a process already has a visible top-level window.
func hasVisibleWindow(pid uint32) bool {
	visMu.Lock()
	defer visMu.Unlock()
	visPID, visFound = pid, false
	pEnumWindows.Call(visCB, 0)
	return visFound
}

// releaseAfterWindow unlocks the foreground ForegroundHold after a visible top-level window of Chrome appears, or when Chrome exits, or after at most 15 seconds.
func releaseAfterWindow(pid uint32, release func()) {
	defer release()
	h, err := syscall.OpenProcess(0x00100000, false, pid) // SYNCHRONIZE: our own handle, not affected by Process.Close
	if err != nil {
		return
	}
	defer syscall.CloseHandle(h)
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); {
		if ev, _ := syscall.WaitForSingleObject(h, 50); ev == syscall.WAIT_OBJECT_0 {
			return
		}
		if hasVisibleWindow(pid) {
			time.Sleep(ForegroundHold)
			return
		}
	}
}

const (
	createNewProcessGroup      = 0x00000200
	detachedProcess            = 0x00000008
	extendedStartupInfoPresent = 0x00080000
	startfUseShowWindow        = 0x00000001
	swShowNoActivate           = 4 // show at normal size and position without activating
	handleFlagInherit          = 0x00000001
	pipeBufferSize             = 1 << 20
	processAccess              = 0x00100000 | 0x0001 | 0x1000 // SYNCHRONIZE | PROCESS_TERMINATE | PROCESS_QUERY_LIMITED_INFORMATION
)

// startupInfoEx is STARTUPINFOEXW (defined here because syscall.StartupInfo declares cbReserved2 / lpReserved2 as blank fields).
type startupInfoEx struct {
	Cb            uint32
	Reserved      *uint16
	Desktop       *uint16
	Title         *uint16
	X, Y          uint32
	XSize, YSize  uint32
	XCountChars   uint32
	YCountChars   uint32
	FillAttribute uint32
	Flags         uint32
	ShowWindow    uint16
	CbReserved2   uint16
	LpReserved2   *byte
	StdInput      syscall.Handle
	StdOutput     syscall.Handle
	StdErr        syscall.Handle
	AttributeList uintptr
}

// FindChrome returns the Chrome executable: ChromePath if configured, otherwise the first of the system-wide (64-bit, 32-bit) and per-user install locations.
func FindChrome() (string, error) {
	if ChromePath != "" {
		if _, err := os.Stat(ChromePath); err != nil {
			return "", fmt.Errorf(i18n.T("the configured chromePath is not usable: %w", "配置的 chromePath 不可用：%w"), err)
		}
		return ChromePath, nil
	}
	for _, k := range []string{"ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA"} {
		if d := os.Getenv(k); d != "" {
			p := filepath.Join(d, "Google", "Chrome", "Application", "chrome.exe")
			if _, err := os.Stat(p); err == nil {
				return p, nil
			}
		}
	}
	return "", errors.New(i18n.T("Chrome not found: install it or set chromePath in config.json", "没有找到 Chrome：请安装，或在 config.json 里设置 chromePath"))
}

// Process is a Chrome main process.
type Process struct {
	PID     uint32
	Created int64              // FILETIME
	Handle  syscall.Handle     // waitable
	Pipe    io.ReadWriteCloser // CDP channel (messages separated by \x00); nil for an existing process opened with Open

	closeOnce sync.Once
}

// Launch starts Chrome without activating it (new process group, no console). The window may not exist yet when it returns.
// The initial position is converted to Chrome's DIPs for the monitor arrangement at launch (ToDIP), so that the window appears on the monitor of
// opt.Bounds right away. Foreground changes are locked from the start until ForegroundHold after the window appears, so that Chrome does not
// take the foreground at startup (see holdForeground).
// The child inherits only the two pipe handles (PROC_THREAD_ATTRIBUTE_HANDLE_LIST), and no TCP debugging port is opened.
// Note: in pipe mode Chrome closes the browser normally by itself once Pipe is closed (or this process exits).
func Launch(opt LaunchOptions) (*Process, error) {
	if opt.UserDataDir == "" {
		return nil, errors.New(i18n.T("missing profile directory", "缺少用户目录"))
	}
	if b := opt.Bounds; b.W > 0 && b.H > 0 {
		mons, _ := winmgr.ListMonitors() // if this fails, ToDIP falls back to global coordinates ÷ scale
		opt.Bounds = ToDIP(b, mons, geom.DeviceScale)
	}
	exe, err := FindChrome()
	if err != nil {
		return nil, err
	}
	argv := Args(exe, opt)
	cl := make([]string, len(argv))
	for i, a := range argv {
		cl[i] = syscall.EscapeArg(a)
	}
	cmdline, err := syscall.UTF16PtrFromString(strings.Join(cl, " "))
	if err != nil {
		return nil, err
	}
	app, _ := syscall.UTF16PtrFromString(exe)
	cwd, _ := syscall.UTF16PtrFromString(os.TempDir())

	si := &startupInfoEx{Flags: startfUseShowWindow, ShowWindow: swShowNoActivate}
	si.Cb = uint32(unsafe.Sizeof(*si))
	flags := uintptr(createNewProcessGroup | detachedProcess)

	var parentR, parentW *os.File
	var childHandles []syscall.Handle
	var attrList []byte
	defer func() {
		for _, h := range childHandles {
			syscall.CloseHandle(h)
		}
	}()
	// toChrome: this process writes → Chrome reads (descriptor 3); fromChrome: Chrome writes (descriptor 4) → this process reads.
	// The handles are created non-inheritable, then only the child's ends are made inheritable.
	var toR, toW, fromR, fromW syscall.Handle
	if err := syscall.CreatePipe(&toR, &toW, nil, pipeBufferSize); err != nil {
		return nil, fmt.Errorf(i18n.T("creating a pipe failed: %w", "创建管道失败：%w"), err)
	}
	if err := syscall.CreatePipe(&fromR, &fromW, nil, pipeBufferSize); err != nil {
		syscall.CloseHandle(toR)
		syscall.CloseHandle(toW)
		return nil, fmt.Errorf(i18n.T("creating a pipe failed: %w", "创建管道失败：%w"), err)
	}
	childHandles = []syscall.Handle{toR, fromW}
	parentW, parentR = os.NewFile(uintptr(toW), "cdp-to-chrome"), os.NewFile(uintptr(fromR), "cdp-from-chrome")
	for _, h := range childHandles {
		if r, _, e := pSetHandleInformation.Call(uintptr(h), handleFlagInherit, handleFlagInherit); r == 0 {
			parentW.Close()
			parentR.Close()
			return nil, fmt.Errorf(i18n.T("making a handle inheritable failed: %w", "设置句柄可继承失败：%w"), e)
		}
	}
	fds, fl := pipeFDs(uintptr(toR), uintptr(fromW))
	crt := EncodeCRTFDs(fds, fl)
	si.CbReserved2, si.LpReserved2 = uint16(len(crt)), &crt[0]
	defer runtime.KeepAlive(crt)

	// Inherit only these two handles.
	var size uintptr
	pInitializeProcThreadAttributeList.Call(0, 1, 0, uintptr(unsafe.Pointer(&size)))
	attrList = make([]byte, size)
	if r, _, e := pInitializeProcThreadAttributeList.Call(uintptr(unsafe.Pointer(&attrList[0])), 1, 0, uintptr(unsafe.Pointer(&size))); r == 0 {
		parentW.Close()
		parentR.Close()
		return nil, fmt.Errorf(i18n.T("initializing the process attribute list failed: %w", "初始化进程属性表失败：%w"), e)
	}
	defer pDeleteProcThreadAttributeList.Call(uintptr(unsafe.Pointer(&attrList[0])))
	if r, _, e := pUpdateProcThreadAttribute.Call(uintptr(unsafe.Pointer(&attrList[0])), 0, procThreadAttributeHandleList,
		uintptr(unsafe.Pointer(&childHandles[0])), uintptr(len(childHandles))*unsafe.Sizeof(childHandles[0]), 0, 0); r == 0 {
		parentW.Close()
		parentR.Close()
		return nil, fmt.Errorf(i18n.T("setting the list of inherited handles failed: %w", "设置继承句柄表失败：%w"), e)
	}
	defer runtime.KeepAlive(childHandles)
	si.AttributeList = uintptr(unsafe.Pointer(&attrList[0]))
	flags |= extendedStartupInfoPresent
	inherit := uintptr(1)

	release := holdForeground()
	var pi syscall.ProcessInformation
	r, _, e := pCreateProcessW.Call(uintptr(unsafe.Pointer(app)), uintptr(unsafe.Pointer(cmdline)), 0, 0, inherit, flags, 0,
		uintptr(unsafe.Pointer(cwd)), uintptr(unsafe.Pointer(si)), uintptr(unsafe.Pointer(&pi)))
	runtime.KeepAlive(attrList)
	if r == 0 {
		release()
		parentW.Close()
		parentR.Close()
		return nil, fmt.Errorf(i18n.T("starting Chrome failed: %w", "启动 Chrome 失败：%w"), e)
	}
	syscall.CloseHandle(pi.Thread)
	go releaseAfterWindow(pi.ProcessId, release)
	p := &Process{PID: pi.ProcessId, Handle: pi.Process}
	var c, x, k, u syscall.Filetime
	if syscall.GetProcessTimes(pi.Process, &c, &x, &k, &u) == nil {
		p.Created = int64(c.HighDateTime)<<32 | int64(c.LowDateTime)
	}
	p.Pipe = &pipe{r: parentR, w: parentW}
	return p, nil
}

// errInvalidParameter is ERROR_INVALID_PARAMETER, which OpenProcess returns for a PID that does not exist.
const errInvalidParameter = syscall.Errno(87)

// Open opens an existing process by PID (for example to adopt it after serve restarts); Pipe is nil. It returns ErrGone if the process does not exist.
func Open(pid uint32) (*Process, error) {
	h, err := syscall.OpenProcess(processAccess, false, pid)
	if errors.Is(err, errInvalidParameter) {
		return nil, ErrGone
	}
	if err != nil {
		return nil, err
	}
	p := &Process{PID: pid, Handle: h}
	var c, x, k, u syscall.Filetime
	if syscall.GetProcessTimes(h, &c, &x, &k, &u) == nil {
		p.Created = int64(c.HighDateTime)<<32 | int64(c.LowDateTime)
	}
	return p, nil
}

// Wait waits for the process to exit; timeout < 0 waits forever. It returns whether the process has exited and the exit code.
func (p *Process) Wait(timeout time.Duration) (exited bool, code uint32) {
	ms := uint32(syscall.INFINITE)
	if timeout >= 0 {
		ms = uint32(timeout / time.Millisecond)
	}
	if ev, _ := syscall.WaitForSingleObject(p.Handle, ms); ev != syscall.WAIT_OBJECT_0 {
		return false, 0
	}
	syscall.GetExitCodeProcess(p.Handle, &code)
	return true, code
}

// Terminate forcibly ends the process through the handle we hold (use it only after a normal close timed out).
func (p *Process) Terminate(code uint32) error { return syscall.TerminateProcess(p.Handle, code) }

// Close closes the CDP pipe and releases the process handle without waiting or terminating.
// In pipe mode closing the pipe makes Chrome close the browser normally (same as closing the window, exit_type is Normal). To wait for the
// exit, call Pipe.Close first, then Wait, and Close last.
func (p *Process) Close() error {
	var err error
	p.closeOnce.Do(func() {
		if p.Pipe != nil {
			p.Pipe.Close()
		}
		err = syscall.CloseHandle(p.Handle)
	})
	return err
}

// pipe holds our two pipe ends (reading Chrome's output, writing to Chrome). On Close, os.File uses CancelIoEx to interrupt blocked reads and writes on pipes.
type pipe struct {
	r, w *os.File
	once sync.Once
}

func (p *pipe) Read(b []byte) (int, error)  { return p.r.Read(b) }
func (p *pipe) Write(b []byte) (int, error) { return p.w.Write(b) }

// Close closes the write end first (Chrome closes the browser when it reads EOF), then the read end.
func (p *pipe) Close() error {
	p.once.Do(func() {
		p.w.Close()
		p.r.Close()
	})
	return nil
}

package winmgr

// Win32 calls: enumeration of monitors, windows and processes, and window placement. Uses only syscall / unsafe from
// the standard library.

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/instance"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	shcore   = syscall.NewLazyDLL("shcore.dll")
	dwmapi   = syscall.NewLazyDLL("dwmapi.dll")
	ntdll    = syscall.NewLazyDLL("ntdll.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	pSetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")
	pEnumDisplayMonitors           = user32.NewProc("EnumDisplayMonitors")
	pGetMonitorInfoW               = user32.NewProc("GetMonitorInfoW")
	pEnumWindows                   = user32.NewProc("EnumWindows")
	pIsWindowVisible               = user32.NewProc("IsWindowVisible")
	pIsIconic                      = user32.NewProc("IsIconic")
	pIsZoomed                      = user32.NewProc("IsZoomed")
	pGetWindowTextW                = user32.NewProc("GetWindowTextW")
	pGetClassNameW                 = user32.NewProc("GetClassNameW")
	pGetWindowThreadProcessId      = user32.NewProc("GetWindowThreadProcessId")
	pGetWindowLongPtrW             = user32.NewProc("GetWindowLongPtrW")
	pSetWindowLongPtrW             = user32.NewProc("SetWindowLongPtrW")
	pGetWindowRect                 = user32.NewProc("GetWindowRect")
	pSetWindowPos                  = user32.NewProc("SetWindowPos")
	pShowWindow                    = user32.NewProc("ShowWindow")
	pPostMessageW                  = user32.NewProc("PostMessageW")
	pGetForegroundWindow           = user32.NewProc("GetForegroundWindow")
	pSetForegroundWindow           = user32.NewProc("SetForegroundWindow")
	pIsWindow                      = user32.NewProc("IsWindow")
	pAttachThreadInput             = user32.NewProc("AttachThreadInput")
	pWindowFromPoint               = user32.NewProc("WindowFromPoint")
	pGetAncestor                   = user32.NewProc("GetAncestor")
	pGetDpiForMonitor              = shcore.NewProc("GetDpiForMonitor")
	pDwmGetWindowAttribute         = dwmapi.NewProc("DwmGetWindowAttribute")
	pNtQueryInformationProcess     = ntdll.NewProc("NtQueryInformationProcess")
	pGetCurrentThreadId            = kernel32.NewProc("GetCurrentThreadId")
	pQueryFullProcessImageNameW    = kernel32.NewProc("QueryFullProcessImageNameW")
	pGetTickCount                  = kernel32.NewProc("GetTickCount")
	pGetLastInputInfo              = user32.NewProc("GetLastInputInfo")
	pGetWindow                     = user32.NewProc("GetWindow")
)

const (
	dpiAwarenessPerMonitorV2 = ^uintptr(3) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = (HANDLE)-4
	monitorInfoPrimary       = 1
	gwlExStyle               = ^uintptr(19) // -20
	dwmwaExtendedFrameBounds = 9
	dwmwaCloaked             = 14
	stillActive              = 259
	swShowNoActivate         = 4 // SW_SHOWNOACTIVATE: show at normal size and position without activation
	swRestore                = 9
	swpNoSize                = 0x0001
	swpNoMove                = 0x0002
	swpNoZOrder              = 0x0004
	swpNoActivate            = 0x0010
	swpFrameChanged          = 0x0020
	swpNoOwnerZOrder         = 0x0200
	wsExNoActivate           = 0x08000000
	wsExAppWindow            = 0x00040000
	wmClose                  = 0x0010
	gwOwner                  = 4
	processQueryLimited      = 0x1000
	processCommandLineInfo   = 60
	statusInfoLengthMismatch = 0xC0000004
)

type rect32 struct{ Left, Top, Right, Bottom int32 }

func (r rect32) toRect() geom.Rect {
	return geom.Rect{X: int(r.Left), Y: int(r.Top), W: int(r.Right - r.Left), H: int(r.Bottom - r.Top)}
}

type monitorInfoEx struct {
	Size    uint32
	Monitor rect32
	Work    rect32
	Flags   uint32
	Device  [32]uint16
}

// InitDPI makes the process per-monitor DPI aware V2; all coordinates are physical pixels from then on. The call
// fails if the exe's application manifest already declares PerMonitorV2, which can be ignored.
func InitDPI() { pSetProcessDpiAwarenessContext.Call(dpiAwarenessPerMonitorV2) }

// The enumeration callbacks are created only once (the number of syscall.NewCallback is limited, so a long-running
// process cannot create new ones each time); results go to package-level variables, serialized by enumMu.
var (
	enumMu    sync.Mutex
	enumMons  []geom.Monitor
	enumHwnds []uintptr
)

var monitorCB = syscall.NewCallback(func(h, _, _, _ uintptr) uintptr {
	mons := &enumMons
	mi := monitorInfoEx{Size: uint32(unsafe.Sizeof(monitorInfoEx{}))}
	if r, _, _ := pGetMonitorInfoW.Call(h, uintptr(unsafe.Pointer(&mi))); r == 0 {
		return 1
	}
	var dx, dy uint32
	dpi := 96
	if r, _, _ := pGetDpiForMonitor.Call(h, 0, uintptr(unsafe.Pointer(&dx)), uintptr(unsafe.Pointer(&dy))); r == 0 && dx > 0 {
		dpi = int(dx)
	}
	*mons = append(*mons, geom.Monitor{
		Device:  strings.TrimPrefix(syscall.UTF16ToString(mi.Device[:]), `\\.\`),
		Primary: mi.Flags&monitorInfoPrimary != 0,
		Bounds:  mi.Monitor.toRect(),
		Work:    mi.Work.toRect(),
		DPI:     dpi,
		Scale:   float64(dpi) / 96,
	})
	return 1
})

// ListMonitors enumerates the monitors (physical pixels).
func ListMonitors() ([]geom.Monitor, error) {
	enumMu.Lock()
	enumMons = nil
	r, _, err := pEnumDisplayMonitors.Call(0, 0, monitorCB, 0)
	mons := enumMons
	enumMu.Unlock()
	if r == 0 {
		return nil, err
	}
	if len(mons) == 0 {
		return nil, errors.New(i18n.T("no monitors found", "没有枚举到显示器"))
	}
	fillDisplayInfo(mons)
	geom.Annotate(mons)
	return mons, nil
}

// MonitorBounds returns the rectangles of all monitors (physical pixels); it does not read refresh rate, EDID etc.
// and is meant for small frequent computations such as positioning popup windows.
func MonitorBounds() []geom.Rect {
	enumMu.Lock()
	enumMons = nil
	pEnumDisplayMonitors.Call(0, 0, monitorCB, 0)
	mons := enumMons
	enumMu.Unlock()
	out := make([]geom.Rect, len(mons))
	for i, m := range mons {
		out[i] = m.Bounds
	}
	return out
}

// Owned reports whether a top-level window has an owner (Chrome's auxiliary windows such as bubbles have one, browser
// windows do not).
func Owned(h uintptr) bool { r, _, _ := pGetWindow.Call(h, gwOwner); return r != 0 }

func windowText(h uintptr) string {
	buf := make([]uint16, 512)
	pGetWindowTextW.Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return syscall.UTF16ToString(buf)
}

func className(h uintptr) string {
	buf := make([]uint16, 256)
	pGetClassNameW.Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return syscall.UTF16ToString(buf)
}

func windowRect(h uintptr) geom.Rect {
	var r rect32
	pGetWindowRect.Call(h, uintptr(unsafe.Pointer(&r)))
	return r.toRect()
}

// FrameRect returns the visible frame of the window (DWM extended frame bounds, without the invisible resize borders
// of Windows 10/11); falls back to GetWindowRect if unavailable.
func FrameRect(h uintptr) geom.Rect {
	var r rect32
	if hr, _, _ := pDwmGetWindowAttribute.Call(h, dwmwaExtendedFrameBounds, uintptr(unsafe.Pointer(&r)), unsafe.Sizeof(r)); hr == 0 {
		return r.toRect()
	}
	return windowRect(h)
}

// ReadWindow reads the attributes of a top-level window.
func ReadWindow(h uintptr) Window {
	var pid uint32
	pGetWindowThreadProcessId.Call(h, uintptr(unsafe.Pointer(&pid)))
	vis, _, _ := pIsWindowVisible.Call(h)
	ico, _, _ := pIsIconic.Call(h)
	zoom, _, _ := pIsZoomed.Call(h)
	ex, _, _ := pGetWindowLongPtrW.Call(h, gwlExStyle)
	var cloaked uint32
	pDwmGetWindowAttribute.Call(h, dwmwaCloaked, uintptr(unsafe.Pointer(&cloaked)), unsafe.Sizeof(cloaked))
	return Window{
		HWND: h, PID: pid, Zoomed: zoom != 0, Rect: windowRect(h),
		WinInfo: WinInfo{
			Visible: vis != 0, Iconic: ico != 0, Cloaked: cloaked != 0,
			ExStyle: uint32(ex), Title: windowText(h), Class: className(h), Frame: FrameRect(h),
		},
	}
}

var enumCB = syscall.NewCallback(func(h, _ uintptr) uintptr {
	enumHwnds = append(enumHwnds, h)
	return 1
})

// ListWindows enumerates all top-level windows in Z order (top to bottom).
func ListWindows() []Window {
	enumMu.Lock()
	enumHwnds = nil
	pEnumWindows.Call(enumCB, 0)
	hs := enumHwnds
	enumMu.Unlock()
	out := make([]Window, 0, len(hs))
	for _, h := range hs {
		out = append(out, ReadWindow(h))
	}
	return out
}

// IsChromeWindow reports whether it is a top-level Chrome browser window (visible, with a title, not a tool window;
// minimized ones included).
func IsChromeWindow(w Window) bool {
	return w.Visible && w.Title != "" && w.Class == "Chrome_WidgetWin_1" && w.ExStyle&WSExToolWindow == 0
}

// ListProcs enumerates processes from a Toolhelp snapshot; the command line is read for chrome.exe only.
func ListProcs() (map[uint32]*Proc, error) {
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer syscall.CloseHandle(snap)
	procs := map[uint32]*Proc{}
	var pe syscall.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	for err = syscall.Process32First(snap, &pe); err == nil; err = syscall.Process32Next(snap, &pe) {
		p := &Proc{PID: pe.ProcessID, Parent: pe.ParentProcessID, Exe: syscall.UTF16ToString(pe.ExeFile[:])}
		if strings.EqualFold(p.Exe, "chrome.exe") {
			if cmd, err := ProcessCommandLine(p.PID); err == nil {
				p.Args = instance.ParseCmdline(cmd)
			}
		}
		procs[p.PID] = p
	}
	return procs, nil
}

// ProcessCommandLine reads a process's command line with NtQueryInformationProcess(ProcessCommandLineInformation).
func ProcessCommandLine(pid uint32) (string, error) {
	h, err := syscall.OpenProcess(processQueryLimited, false, pid)
	if err != nil {
		return "", err
	}
	defer syscall.CloseHandle(h)
	size := uint32(4096)
	for range 3 {
		buf := make([]byte, size)
		var ret uint32
		st, _, _ := pNtQueryInformationProcess.Call(uintptr(h), processCommandLineInfo,
			uintptr(unsafe.Pointer(&buf[0])), uintptr(size), uintptr(unsafe.Pointer(&ret)))
		if uint32(st) == statusInfoLengthMismatch && ret > size {
			size = ret
			continue
		}
		if st != 0 {
			return "", syscall.Errno(st)
		}
		// The buffer starts with UNICODE_STRING{Length, MaximumLength, Buffer}, where Buffer points into this same
		// buffer
		n := int(*(*uint16)(unsafe.Pointer(&buf[0])))
		ptr := *(*uintptr)(unsafe.Pointer(&buf[unsafe.Sizeof(uintptr(0))]))
		off := int(ptr - uintptr(unsafe.Pointer(&buf[0])))
		if off < 0 || off+n > len(buf) {
			return "", errors.New(i18n.T("command line buffer out of bounds", "命令行缓冲区越界"))
		}
		return syscall.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Pointer(&buf[off])), n/2)), nil
	}
	return "", errors.New(i18n.T("command line too long", "命令行过长"))
}

// ProcessCreated returns the creation time of the process (FILETIME, 100 ns); an error if the process does not exist
// or has exited.
func ProcessCreated(pid uint32) (int64, error) {
	h, err := syscall.OpenProcess(processQueryLimited, false, pid)
	if err != nil {
		return 0, err
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return 0, err
	}
	if code != stillActive {
		return 0, errors.New(i18n.T("process has exited", "进程已退出"))
	}
	var c, e, k, u syscall.Filetime
	if err := syscall.GetProcessTimes(h, &c, &e, &k, &u); err != nil {
		return 0, err
	}
	return int64(c.HighDateTime)<<32 | int64(c.LowDateTime), nil
}

// ParentPID gets InheritedFromUniqueProcessId with NtQueryInformationProcess(ProcessBasicInformation).
func ParentPID(pid uint32) (uint32, error) {
	h, err := syscall.OpenProcess(processQueryLimited, false, pid)
	if err != nil {
		return 0, err
	}
	defer syscall.CloseHandle(h)
	var pbi [6]uintptr
	if st, _, _ := pNtQueryInformationProcess.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&pbi[0])), unsafe.Sizeof(pbi), 0); st != 0 {
		return 0, syscall.Errno(st)
	}
	return uint32(pbi[5]), nil
}

// IsWindow reports whether the window handle is valid.
func IsWindow(h uintptr) bool { r, _, _ := pIsWindow.Call(h); return r != 0 }

// IsIconic / IsZoomed: whether the window is minimized / maximized.
func IsIconic(h uintptr) bool { r, _, _ := pIsIconic.Call(h); return r != 0 }
func IsZoomed(h uintptr) bool { r, _, _ := pIsZoomed.Call(h); return r != 0 }

// Foreground returns the foreground window.
func Foreground() uintptr { r, _, _ := pGetForegroundWindow.Call(); return r }

// WindowPID returns the PID of the window's process; 0 if unavailable.
func WindowPID(h uintptr) uint32 {
	var pid uint32
	pGetWindowThreadProcessId.Call(h, uintptr(unsafe.Pointer(&pid)))
	return pid
}

// MarkForeground notes the foreground window and the time before an instance window is placed or started, for
// RestoreForeground.
func MarkForeground() FgMark { return FgMark{HWND: Foreground(), Tick: tickNow()} }

// RestoreForeground gives the foreground back after an instance window was placed or started, but only if the current
// foreground is a window of the Chrome instances pids (taken by us / by Chrome); if it is elsewhere (the user
// switched to another program meanwhile and it was not taken) nothing is done (see ForegroundStolen). It goes back to
// the foreground window from just before the instance window took over (by the foreground change records: the last
// non-instance window after mark and before the instance window became the foreground; the window in mark without
// records; see RestoreTarget), so a user who switched to another program meanwhile is not pulled back to the window
// from before the placement. Nothing is done either if the user clicked this instance window or its taskbar button
// (the last non-injected click after mark landed on it, or landed on the taskbar within UserClickMS of it becoming
// the foreground, see UserPicked), so that the user's click is not undone. It reports whether the foreground is now
// not a stolen one (not on these instance windows, never taken, given back, or clicked by the user). Under the
// foreground lock a plain SetForegroundWindow is often refused, so this thread's input is attached to the current
// foreground thread first.
func RestoreForeground(mark FgMark, pids []uint32) bool {
	ours := func(h uintptr) bool {
		pid := WindowPID(h)
		return pid != 0 && slices.Contains(pids, pid)
	}
	cur := Foreground()
	recs, recOK := foregroundRecs()
	prev := RestoreTarget(recs, recOK, mark, cur, ours)
	kept := func(h uintptr) bool { return h == prev || !ours(h) }
	if !ForegroundStolen(prev, cur, ours) || !IsWindow(prev) {
		return kept(cur)
	}
	if UserPicked(cur, clicksSinceTick(mark.Tick), foregroundAgo(cur, mark.Tick)) {
		return true
	}
	fgThread, _, _ := pGetWindowThreadProcessId.Call(cur, 0)
	me, _, _ := pGetCurrentThreadId.Call()
	if fgThread != 0 && fgThread != me {
		pAttachThreadInput.Call(me, fgThread, 1)
		defer pAttachThreadInput.Call(me, fgThread, 0)
	}
	pSetForegroundWindow.Call(prev)
	return kept(Foreground())
}

// Activate restores the window and makes it the foreground (for "Bring to front" in the tray; the caller must have
// just received user input, otherwise it has no right to set the foreground).
func Activate(h uintptr) {
	if IsIconic(h) {
		pShowWindow.Call(h, swRestore)
	}
	pSetForegroundWindow.Call(h)
}

// moveWindowTries first restores a maximized / minimized window, then puts its visible frame on the target rectangle
// (no activation, Z order unchanged). When a window moves between monitors with different DPI, Chrome changes its
// size to the suggested rectangle of WM_DPICHANGED and the border width changes with the DPI too, so the frame is
// read back and, if it differs, placed again, at most tries times (waiting 150 ms each time).
func moveWindowTries(h uintptr, target geom.Rect, tries int) geom.Rect {
	for range 2 {
		if !IsIconic(h) && !IsZoomed(h) {
			break
		}
		pShowWindow.Call(h, swShowNoActivate)
		time.Sleep(100 * time.Millisecond)
	}
	var fr geom.Rect
	for range tries {
		wr, f := windowRect(h), FrameRect(h)
		l, t := f.X-wr.X, f.Y-wr.Y
		r, b := wr.Right()-f.Right(), wr.Bottom()-f.Bottom()
		pSetWindowPos.Call(h, 0, uintptr(target.X-l), uintptr(target.Y-t),
			uintptr(target.W+l+r), uintptr(target.H+t+b), swpNoZOrder|swpNoActivate|swpNoOwnerZOrder)
		time.Sleep(150 * time.Millisecond)
		if fr = FrameRect(h); fr == target {
			break
		}
	}
	return fr
}

// RaiseNoActivate raises the instance above ordinary windows, only at start; it does not make it permanently topmost
// and does not activate it.
func RaiseNoActivate(h uintptr) {
	pSetWindowPos.Call(h, 0, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate|swpNoOwnerZOrder)
}

// SetNoActivate sets / clears WS_EX_NOACTIVATE on the window (activation by a program does not take the foreground);
// when setting it, WS_EX_APPWINDOW is added to keep the taskbar button. It refreshes the frame and reports whether
// anything changed. Chrome still activates its window itself on a user mouse click, which this style does not
// prevent.
func SetNoActivate(h uintptr, on bool) bool {
	ex, _, _ := pGetWindowLongPtrW.Call(h, gwlExStyle)
	want := ex &^ wsExNoActivate
	if on {
		want = ex | wsExNoActivate | wsExAppWindow
	}
	if want == ex {
		return false
	}
	pSetWindowLongPtrW.Call(h, gwlExStyle, want)
	pSetWindowPos.Call(h, 0, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoZOrder|swpNoActivate|swpNoOwnerZOrder|swpFrameChanged)
	return true
}

// PostClose sends WM_CLOSE to the window (same as clicking the close button; Chrome records a clean exit).
func PostClose(h uintptr) { pPostMessageW.Call(h, wmClose, 0, 0) }

// processExe returns the executable name of the process (without path, such as explorer.exe); empty if unavailable.
func processExe(pid uint32) string {
	h, err := syscall.OpenProcess(processQueryLimited, false, pid)
	if err != nil {
		return ""
	}
	defer syscall.CloseHandle(h)
	buf := make([]uint16, 1024)
	n := uint32(len(buf))
	if r, _, _ := pQueryFullProcessImageNameW.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n))); r == 0 {
		return ""
	}
	p := syscall.UTF16ToString(buf[:n])
	return p[strings.LastIndexAny(p, `\/`)+1:]
}

// tickNow returns the milliseconds since boot (GetTickCount, wraps after about 49.7 days), the same clock as WinEvent
// event times and the mouse hook's message times.
func tickNow() uint32 { r, _, _ := pGetTickCount.Call(); return uint32(r) }

// lastInputAgoAt returns how many milliseconds before the time at (such as when a foreground event happened) the last
// keyboard or mouse input was (this session, GetLastInputInfo), and whether it was a mouse action (same time as the
// last mouse action recorded by the mouse hook). If the input came after at (the event is processed late and the user
// went on), the input before the event cannot be known and the result is -1; also -1 if unavailable.
func lastInputAgoAt(at uint32) (int64, bool) {
	var li struct{ Size, Time uint32 } // LASTINPUTINFO
	li.Size = uint32(unsafe.Sizeof(li))
	if r, _, _ := pGetLastInputInfo.Call(uintptr(unsafe.Pointer(&li))); r == 0 {
		return -1, false
	}
	ago := inputBefore(at, li.Time)
	if ago < 0 {
		return -1, false
	}
	mouseAt, ok := lastMouseTick()
	return ago, inputIsMouse(li.Time, mouseAt, ok)
}

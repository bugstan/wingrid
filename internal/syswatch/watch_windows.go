package syswatch

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/bugstan/wingrid/internal/i18n"
)

// Win32 procedures used only by this package (declared locally).
var (
	modUser32   = syscall.NewLazyDLL("user32.dll")
	modKernel32 = syscall.NewLazyDLL("kernel32.dll")
	modWtsapi32 = syscall.NewLazyDLL("wtsapi32.dll")

	procRegisterClassExW                   = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW                    = modUser32.NewProc("CreateWindowExW")
	procDestroyWindow                      = modUser32.NewProc("DestroyWindow")
	procDefWindowProcW                     = modUser32.NewProc("DefWindowProcW")
	procGetMessageW                        = modUser32.NewProc("GetMessageW")
	procTranslateMessage                   = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW                   = modUser32.NewProc("DispatchMessageW")
	procPostMessageW                       = modUser32.NewProc("PostMessageW")
	procPostQuitMessage                    = modUser32.NewProc("PostQuitMessage")
	procRegisterPowerSettingNotification   = modUser32.NewProc("RegisterPowerSettingNotification")
	procUnregisterPowerSettingNotification = modUser32.NewProc("UnregisterPowerSettingNotification")
	procGetModuleHandleW                   = modKernel32.NewProc("GetModuleHandleW")
	procWTSRegisterSessionNotification     = modWtsapi32.NewProc("WTSRegisterSessionNotification")
	procWTSUnRegisterSessionNotification   = modWtsapi32.NewProc("WTSUnRegisterSessionNotification")
	procWTSQuerySessionInformationW        = modWtsapi32.NewProc("WTSQuerySessionInformationW")
	procWTSFreeMemory                      = modWtsapi32.NewProc("WTSFreeMemory")
)

const (
	wmDestroy = 0x0002
	wmClose   = 0x0010
	wmAppQuit = 0x8000 + 0x51 // WM_APP + n: after ctx is canceled the message thread itself unregisters and destroys the window

	wsExToolWindow           = 0x00000080
	wsPopup                  = 0x80000000
	notifyForThisSession     = 0
	deviceNotifyWindowHandle = 0
	wtsCurrentServerHandle   = 0
	wtsCurrentSession        = 0xFFFFFFFF // WTS_CURRENT_SESSION
	wtsSessionInfoEx         = 25         // WTS_INFO_CLASS.WTSSessionInfoEx

	// windowClass is the class name of the hidden window, windowTitle its title.
	windowClass = "wingrid-syswatch"
	windowTitle = "wingrid syswatch"
)

type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	// GUID_CONSOLE_DISPLAY_STATE {6FE69556-704A-47A0-8F24-C28D936FDA47}
	guidConsoleDisplayState = guid{0x6FE69556, 0x704A, 0x47A0, [8]byte{0x8F, 0x24, 0xC2, 0x8D, 0x93, 0x6F, 0xDA, 0x47}}
)

// powerBroadcastSetting is POWERBROADCAST_SETTING (with Data read as a DWORD).
type powerBroadcastSetting struct {
	PowerSetting guid
	DataLength   uint32
	Data         uint32
}

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type winMsg struct {
	HWND    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      [2]int32
	Private uint32
}

// The window class and callback are registered once per process (the number of syscall.NewCallback callbacks is limited).
var (
	classOnce sync.Once
	classErr  error
	watchers  sync.Map // hwnd → *watcher
)

func registerClass() error {
	classOnce.Do(func() {
		inst, _, _ := procGetModuleHandleW.Call(0)
		cls, _ := syscall.UTF16PtrFromString(windowClass)
		wc := wndClassEx{WndProc: syscall.NewCallback(wndProc), Instance: inst, ClassName: cls}
		wc.Size = uint32(unsafe.Sizeof(wc))
		if r, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
			classErr = fmt.Errorf(i18n.T("RegisterClassEx: %v", "RegisterClassEx：%v"), err)
		}
	})
	return classErr
}

type watcher struct {
	hwnd   uintptr
	tr     *tracker
	hPower uintptr
	wts    bool
	q      *queue
	status *Status // set to the state of tr after each session / power message
}

// wtsInfoEx is the beginning of WTSINFOEXW (Level and the first three fields of WTSINFOEX_LEVEL1_W).
type wtsInfoEx struct {
	Level        uint32
	_            uint32 // the union is aligned to 8 bytes (WTSINFOEX_LEVEL1_W contains LARGE_INTEGER)
	SessionID    uint32
	SessionState int32
	SessionFlags int32
}

// queryLocked asks WTSQuerySessionInformation(WTSSessionInfoEx) whether this session is locked right now (when it was
// locked before serve started, no lock notification arrives any more).
func queryLocked() (bool, error) {
	var buf uintptr
	var n uint32
	r, _, err := procWTSQuerySessionInformationW.Call(wtsCurrentServerHandle, wtsCurrentSession, wtsSessionInfoEx,
		uintptr(unsafe.Pointer(&buf)), uintptr(unsafe.Pointer(&n)))
	if r == 0 {
		return false, fmt.Errorf(i18n.T("WTSQuerySessionInformation: %v", "WTSQuerySessionInformation：%v"), err)
	}
	defer procWTSFreeMemory.Call(buf)
	if n < uint32(unsafe.Sizeof(wtsInfoEx{})) {
		return false, fmt.Errorf(i18n.T("WTSINFOEX has only %d bytes", "WTSINFOEX 只有 %d 字节"), n)
	}
	info := ptrAt[wtsInfoEx](buf)
	return lockedFromSessionFlags(info.Level, info.SessionFlags)
}

// Watch creates a hidden top-level window on a dedicated OS thread and runs its message loop. It returns the event
// channel (only session lock and screen off; monitor changes are found by polling in serve, not here) and the live
// session state (see State). After ctx is canceled it unregisters the notifications, destroys the window and closes the
// channel (events after the cancel are dropped). The window procedure blocks WM_CLOSE, so only canceling ctx destroys
// the window.
func Watch(ctx context.Context) (<-chan Event, *Status, error) {
	if err := registerClass(); err != nil {
		return nil, nil, err
	}
	q := newQueue(ctx)
	status := &Status{}
	started := make(chan uintptr, 1)
	var createErr error
	go func() {
		runtime.LockOSThread() // the window and message loop belong to the thread that created them, so it stays locked until it ends
		defer runtime.UnlockOSThread()
		w := &watcher{tr: newTracker(), q: q, status: status}
		if createErr = w.create(); createErr != nil {
			started <- 0
			return
		}
		started <- w.hwnd
		var m winMsg
		for {
			r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if int32(r) <= 0 { // 0 is WM_QUIT, -1 an error
				break
			}
			procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}
		q.close()
	}()
	hwnd := <-started
	if hwnd == 0 {
		q.close()
		return nil, nil, createErr
	}
	go func() {
		select {
		case <-ctx.Done():
			procPostMessageW.Call(hwnd, wmAppQuit, 0, 0)
		case <-q.closed:
		}
	}()
	return q.out, status, nil
}

// create makes the window and registers the notifications; when a step fails, the steps already done are undone.
func (w *watcher) create() error {
	inst, _, _ := procGetModuleHandleW.Call(0)
	cls, _ := syscall.UTF16PtrFromString(windowClass)
	title, _ := syscall.UTF16PtrFromString(windowTitle)
	h, _, err := procCreateWindowExW.Call(wsExToolWindow, uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(title)),
		wsPopup, 0, 0, 0, 0, 0, 0, inst, 0) // without WS_VISIBLE, always hidden
	if h == 0 {
		return fmt.Errorf(i18n.T("CreateWindowEx: %v", "CreateWindowEx：%v"), err)
	}
	w.hwnd = h
	watchers.Store(h, w) // store before registering: registering the power setting makes the system send the current state synchronously
	fail := func(e error) error {
		w.unregister()
		watchers.Delete(h)
		procDestroyWindow.Call(h)
		return e
	}
	if r, _, err := procWTSRegisterSessionNotification.Call(h, notifyForThisSession); r == 0 {
		return fail(fmt.Errorf(i18n.T("WTSRegisterSessionNotification: %v", "WTSRegisterSessionNotification：%v"), err))
	}
	w.wts = true
	// Register first, then query the initial state: later lock / unlock notifications override it in order in the message loop
	locked, qerr := queryLocked()
	w.status.InitErr = qerr
	w.tr.initialLock(locked)
	w.status.Set(w.tr.state())
	r, _, err := procRegisterPowerSettingNotification.Call(h, uintptr(unsafe.Pointer(&guidConsoleDisplayState)), deviceNotifyWindowHandle)
	if r == 0 {
		return fail(fmt.Errorf(i18n.T("RegisterPowerSettingNotification: %v", "RegisterPowerSettingNotification：%v"), err))
	}
	w.hPower = r
	return nil
}

func (w *watcher) unregister() {
	if w.wts {
		procWTSUnRegisterSessionNotification.Call(w.hwnd)
		w.wts = false
	}
	if w.hPower != 0 {
		procUnregisterPowerSettingNotification.Call(w.hPower)
		w.hPower = 0
	}
}

// ptrAt turns a pointer in a message parameter into *T (through the address of the variable, which avoids the unsafeptr warning of go vet).
func ptrAt[T any](p uintptr) *T { return *(**T)(unsafe.Pointer(&p)) }

func wndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	v, ok := watchers.Load(hwnd)
	if !ok {
		r, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
		return r
	}
	w := v.(*watcher)
	now := time.Now()
	switch msg {
	case wmWTSSessionChange:
		if ev, ok := w.tr.session(uint32(wParam), now); ok {
			w.q.push(ev)
		}
		w.status.Set(w.tr.state())
	case wmPowerBroadcast:
		if wParam == pbtPowerSettingChange {
			if lParam != 0 {
				s := ptrAt[powerBroadcastSetting](lParam)
				if s.PowerSetting == guidConsoleDisplayState && s.DataLength >= 4 {
					if ev, ok := w.tr.displayState(s.Data, now); ok {
						w.q.push(ev)
					}
					w.status.Set(w.tr.state())
				}
			}
		}
		return 1 // TRUE: do not refuse a request to suspend
	case wmClose: // WM_CLOSE from another program does not destroy the window (DefWindowProc would)
		return 0
	case wmAppQuit:
		procDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy: // unregister the notifications, then leave the message loop
		w.unregister()
		watchers.Delete(hwnd)
		procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return r
}

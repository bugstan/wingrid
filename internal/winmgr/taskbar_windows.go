package winmgr

// Which taskbar a button belongs to: when a window is shown, Explorer decides by
// MonitorFromWindow(MONITOR_DEFAULTTOPRIMARY) which taskbar gets the button (the monitor it intersects most, the
// primary if none), and afterwards moves it only when the system sends HSHELL_MONITORCHANGED (the window's "nearest
// monitor" changed). A window created off screen whose nearest monitor already is the target monitor does not cause
// this notification when it is moved into the slot, and the button would stay on the primary monitor's taskbar. In
// that case ITaskbarList removes and adds the button again, and it appears at once on the taskbar of the monitor the
// window is on (the window is neither moved nor activated, the foreground does not change; the button goes to the end
// of that taskbar).

import (
	"errors"
	"fmt"
	"syscall"
	"time"
	"unsafe"

	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
)

type guid struct {
	D1 uint32
	D2 uint16
	D3 uint16
	D4 [8]byte
}

var (
	ole32              = syscall.NewLazyDLL("ole32.dll")
	pCoInitializeEx    = ole32.NewProc("CoInitializeEx")
	pCoUninitialize    = ole32.NewProc("CoUninitialize")
	pCoCreateInstance  = ole32.NewProc("CoCreateInstance")
	pMonitorFromWindow = user32.NewProc("MonitorFromWindow")

	clsidTaskbarList = guid{0x56FDF344, 0xFD6D, 0x11d0, [8]byte{0x95, 0x8A, 0x00, 0x60, 0x97, 0xC9, 0xA0, 0x90}}
	iidITaskbarList  = guid{0x56FDF342, 0xFD6D, 0x11d0, [8]byte{0x95, 0x8A, 0x00, 0x60, 0x97, 0xC9, 0xA0, 0x90}}
)

const (
	monitorDefaultToPrimary = 1
	coinitApartmentThreaded = 0x2
	clsctxInprocServer      = 0x1
	// ITaskbarList vtable indexes (IUnknown takes 0 to 2)
	tbHrInit    = 3
	tbAddTab    = 4
	tbDeleteTab = 5
)

// WindowMonitor returns the monitor the window intersects most, the primary monitor if none (the same rule Explorer
// uses to decide where the taskbar button goes).
func WindowMonitor(h uintptr) uintptr {
	r, _, _ := pMonitorFromWindow.Call(h, monitorDefaultToPrimary)
	return r
}

// comCall calls a COM method by vtable index (the first field of obj is the vtable pointer).
//
//go:uintptrescapes
func comCall(obj uintptr, idx int, args ...uintptr) uintptr {
	o := *(**[1]uintptr)(unsafe.Pointer(&obj))
	vt := o[0]
	fn := (*(**[16]uintptr)(unsafe.Pointer(&vt)))[idx]
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{obj}, args...)...)
	return r
}

func hrErr(what string, hr uintptr) error {
	if int32(hr) < 0 {
		return fmt.Errorf(i18n.T("%s failed (0x%08X)", "%s 失败（0x%08X）"), what, uint32(hr))
	}
	return nil
}

// RefreshTaskbarButton makes the taskbar register the window's button again (ITaskbarList::DeleteTab + AddTab), so
// that it appears on the taskbar of the monitor the window is on. The COM calls run on a separate locked thread and
// are waited for at most timeout; an error is returned when Explorer is not running or on a timeout, and callers only
// log it. While a timed-out call is still stuck (Explorer is not responding), further calls return an error at once
// without starting another thread (see lockedCall).
func RefreshTaskbarButton(h uintptr, timeout time.Duration) error {
	return taskbarCall.run(func() error { return refreshTab(h) }, timeout, errors.New(i18n.T("re-registering the taskbar button timed out", "重新登记任务栏按钮超时")))
}

// taskbarCall is the locked thread used by the COM calls that re-register taskbar buttons.
var taskbarCall lockedCall

func refreshTab(h uintptr) error {
	switch hr, _, _ := pCoInitializeEx.Call(0, coinitApartmentThreaded); uint32(hr) {
	case 0, 1: // both S_OK and S_FALSE must be paired
		defer pCoUninitialize.Call()
	default:
		return hrErr("CoInitializeEx", hr)
	}
	var tl uintptr
	hr, _, _ := pCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidTaskbarList)), 0, clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidITaskbarList)), uintptr(unsafe.Pointer(&tl)))
	if err := hrErr(i18n.T("creating TaskbarList", "创建 TaskbarList"), hr); err != nil {
		return err
	}
	defer comCall(tl, 2) // Release
	if err := hrErr("ITaskbarList::HrInit", comCall(tl, tbHrInit)); err != nil {
		return err
	}
	if err := hrErr("ITaskbarList::DeleteTab", comCall(tl, tbDeleteTab, h)); err != nil {
		return err
	}
	return hrErr("ITaskbarList::AddTab", comCall(tl, tbAddTab, h))
}

// PlaceWindow puts the window's visible frame on the target rectangle without activating it (reads it back and
// retries, up to 5 attempts, see moveWindowTries). When the window was on different monitors before and after, the
// taskbar button is re-registered (waiting at most 3 seconds) and a non-nil ButtonRefresh is returned for the caller
// to log. New starts, adoption (place / placeAll), relayout and move after monitor changes, and auto-restore all
// place windows through it.
func PlaceWindow(h uintptr, target geom.Rect) (geom.Rect, *ButtonRefresh) {
	return placeWindowTries(h, target, 5)
}

// PlaceMain places the instance's main window into slot, positioned by geometry like popup windows (placePopup) and
// without telling the main window from one left after it closed: a window that fits goes into the slot, a normal
// window that does not fit keeps its overhang off other monitors and covers as little as possible of other slots on
// the same one. It goes through placeWindowTries, so the taskbar button is re-registered when the monitor changes.
// Restore, adoption by place, and move all place the main window through it. It returns the visible frame read back
// and the last non-nil ButtonRefresh (for the caller to log).
func PlaceMain(h uintptr, slot geom.Rect) (geom.Rect, *ButtonRefresh) {
	var last *ButtonRefresh
	move := func(tries int) func(uintptr, geom.Rect) geom.Rect {
		return func(h uintptr, r geom.Rect) geom.Rect {
			fr, br := placeWindowTries(h, r, tries)
			if br != nil {
				last = br
			}
			return fr
		}
	}
	fr := placePopup(h, slot, FrameRect(h), MonitorBounds, move(1), move(5))
	return fr, last
}

// placeWindowTries is PlaceWindow with at most tries attempts when the frame read back differs (use 1 when the target
// size may be unreachable, to avoid waiting for useless retries).
func placeWindowTries(h uintptr, target geom.Rect, tries int) (geom.Rect, *ButtonRefresh) {
	return placeKeepingButton(h, target, WindowMonitor, FrameRect,
		func(h uintptr, r geom.Rect) geom.Rect { return moveWindowTries(h, r, tries) },
		func(h uintptr) error { return RefreshTaskbarButton(h, 3*time.Second) })
}

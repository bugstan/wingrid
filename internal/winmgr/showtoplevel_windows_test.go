package winmgr

import (
	"runtime"
	"syscall"
	"testing"
	"unsafe"
)

// EVENT_OBJECT_SHOW is sent for child windows too (idObject is also OBJID_WINDOW): a visible Chrome_WidgetWin_1 child
// window in the instance's process must not be registered as a popup window (SetWindowPos would then move it by
// screen coordinates) nor get WS_EX_NOACTIVATE. The test creates an off-screen non-activating tool window as the main
// window with a window class of that name registered by this process, creates a visible child window under it, and
// sends a SHOW event directly.
func TestShowEventIgnoresChildWindow(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var (
		k32               = syscall.NewLazyDLL("kernel32.dll")
		pGetModuleHandleW = k32.NewProc("GetModuleHandleW")
		pGetCurrentProcID = k32.NewProc("GetCurrentProcessId")
		pRegisterClassExW = user32.NewProc("RegisterClassExW")
		pUnregisterClassW = user32.NewProc("UnregisterClassW")
		pCreateWindowExW  = user32.NewProc("CreateWindowExW")
		pDestroyWindow    = user32.NewProc("DestroyWindow")
		pDefWindowProcW   = user32.NewProc("DefWindowProcW")
	)
	const (
		wsPopup        = 0x80000000
		wsChild        = 0x40000000
		wsVisible      = 0x10000000
		wsExToolWindow = 0x00000080
	)
	type wndClassEx struct {
		Size, Style                uint32
		WndProc                    uintptr
		ClsExtra, WndExtra         int32
		Instance, Icon, Cursor, Bg uintptr
		MenuName, ClassName        *uint16
		IconSm                     uintptr
	}
	inst, _, _ := pGetModuleHandleW.Call(0)
	cls, _ := syscall.UTF16PtrFromString("Chrome_WidgetWin_1")
	wc := wndClassEx{WndProc: pDefWindowProcW.Addr(), Instance: inst, ClassName: cls}
	wc.Size = uint32(unsafe.Sizeof(wc))
	if r, _, err := pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		t.Fatalf("RegisterClassExW: %v", err)
	}
	defer pUnregisterClassW.Call(uintptr(unsafe.Pointer(cls)), inst)
	parent, _, err := pCreateWindowExW.Call(wsExToolWindow|wsExNoActivate, uintptr(unsafe.Pointer(cls)), 0, wsPopup,
		uintptr(^uint32(32000-1)), uintptr(^uint32(32000-1)), 200, 200, 0, 0, inst, 0) // off screen (-32000, -32000)
	if parent == 0 {
		t.Fatalf("create the main window: %v", err)
	}
	defer pDestroyWindow.Call(parent)
	child, _, err := pCreateWindowExW.Call(0, uintptr(unsafe.Pointer(cls)), 0, wsChild|wsVisible, 0, 0, 100, 100, parent, 0, inst, 0)
	if child == 0 {
		t.Fatalf("create the child window: %v", err)
	}
	pShowWindow.Call(parent, swShowNoActivate)
	if w := ReadWindow(child); !NoActivateCandidate(w.WinInfo) || Owned(child) {
		t.Fatalf("precondition failed: the child window should be visible, without owner, of class Chrome_WidgetWin_1: %+v owned=%v", w.WinInfo, Owned(child))
	}
	pid, _, _ := pGetCurrentProcID.Call()
	tr := &Tracker{items: map[int]*tracked{9999: {Tracked: Tracked{PID: uint32(pid), HWND: parent}, port: 9999}}}
	tr.onWinEvent(eventObjectShow, child, 0)
	it := tr.items[9999]
	if tr.popupDue || len(it.popups) != 0 || len(it.ignored) != 0 {
		t.Errorf("child window registered as a popup window: popupDue=%v popups=%v ignored=%v", tr.popupDue, it.popups, it.ignored)
	}
	if ex, _, _ := pGetWindowLongPtrW.Call(child, gwlExStyle); ex&wsExNoActivate != 0 {
		t.Errorf("child window got WS_EX_NOACTIVATE (0x%X)", ex)
	}
}

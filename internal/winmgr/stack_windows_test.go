package winmgr

import (
	"log"
	"runtime"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/bugstan/wingrid/internal/geom"
)

// All top-level windows of an instance are placed in the instance's slot: while the main window exists, popup windows
// are stacked with it in the same slot and put back when they leave it; after the main window closed the remaining
// window stays in the slot (tracking switches to it without moving it, the registered HWND and placement result are
// updated) and is put back when it leaves; windows that appear during Hold are not picked as the instance's window
// and not moved.
// Off-screen non-activating windows of a Chrome_WidgetWin_1 class registered by this process stand in for Chrome's
// windows (WS_EX_NOACTIVATE without WS_EX_APPWINDOW, so no taskbar button; Peek keeps window tracking from adding the
// style). The slot is off screen too; tick is called directly, and the windows are destroyed afterwards.
// Windows must be destroyed and have their messages processed on the thread that created them, so the three parts run
// one after another on the thread locked by this test, not as subtests.
func TestTrackerKeepsInstanceWindowsInSlot(t *testing.T) {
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
	const wsPopup = 0x80000000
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

	slot := geom.Rect{X: -30000, Y: -30000, W: 300, H: 400} // off-screen slot
	away := geom.Rect{X: -29000, Y: -29500, W: 300, H: 400} // another off-screen place (moved away by the user)
	var made []uintptr
	defer func() {
		for _, h := range made {
			pDestroyWindow.Call(h)
		}
	}()
	create := func(title string, r geom.Rect) uintptr {
		t.Helper()
		name, _ := syscall.UTF16PtrFromString(title)
		h, _, err := pCreateWindowExW.Call(wsExNoActivate, uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(name)), wsPopup,
			uintptr(r.X), uintptr(r.Y), uintptr(r.W), uintptr(r.H), 0, 0, inst, 0)
		if h == 0 {
			t.Fatalf("create window: %v", err)
		}
		made = append(made, h)
		pShowWindow.Call(h, swShowNoActivate)
		if f := FrameRect(h); f != r {
			t.Fatalf("precondition failed: window %q created at %v, want %v", title, f, r)
		}
		return h
	}
	move := func(h uintptr, r geom.Rect) {
		pSetWindowPos.Call(h, 0, uintptr(r.X), uintptr(r.Y), uintptr(r.W), uintptr(r.H), swpNoZOrder|swpNoActivate|swpNoOwnerZOrder)
	}
	destroy := func(h uintptr) {
		pDestroyWindow.Call(h)
		if IsWindow(h) {
			t.Fatal("window was not destroyed")
		}
	}
	pid, _, _ := pGetCurrentProcID.Call()

	type restored struct {
		slot  int
		frame geom.Rect
		hwnd  uintptr
	}
	var gotRestored []restored
	var gotHwnd []uintptr
	var gotEvents []string
	cb := Callbacks{
		OnEvent:    func(_ int, kind string, _ *geom.Rect) { gotEvents = append(gotEvents, kind) },
		OnRestored: func(_, s int, fr geom.Rect, h uintptr) { gotRestored = append(gotRestored, restored{s, fr, h}) },
		OnHwnd:     func(_ int, h uintptr) { gotHwnd = append(gotHwnd, h) },
		SlotRect:   func(no int) (geom.Rect, bool) { return slot, no == 1 },
		PickSlot: func(int, map[uintptr]bool) (geom.Slot, error) {
			return geom.Slot{No: 1, Rect: slot}, nil
		},
		Logf: log.Printf, // the goroutine placing popup windows may log after the test has ended, so not t.Logf
	}
	const port = 9999
	newTracker := func(main uintptr, popups []uintptr, ignored []uintptr) (*Tracker, *tracked) {
		tr := &Tracker{cb: cb, items: map[int]*tracked{}}
		tr.Set(port, Tracked{PID: uint32(pid), HWND: main, Slot: 1, Placed: &slot, Peek: true})
		it := tr.items[port]
		it.popups = map[uintptr]*popupWin{}
		for _, h := range popups {
			s, p := slot, slot
			it.popups[h] = &popupWin{slot: &s, placed: &p}
		}
		it.ignored = map[uintptr]bool{}
		for _, h := range ignored {
			it.ignored[h] = true
		}
		return tr, it
	}
	// waitPopups waits for the goroutines placing popup windows. The windows belong to this thread and SetWindowPos
	// from another thread needs this thread to process messages, so messages are dispatched while waiting
	waitPopups := func(tr *Tracker, it *tracked) {
		t.Helper()
		var msg [48]byte
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			for {
				if ok, _, _ := pPeekMessageW.Call(uintptr(unsafe.Pointer(&msg[0])), 0, 0, 0, pmRemove); ok == 0 {
					break
				}
				pTranslateMessage.Call(uintptr(unsafe.Pointer(&msg[0])))
				pDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg[0])))
			}
			busy := false
			tr.mu.Lock()
			for _, p := range it.popups {
				busy = busy || p.busy
			}
			tr.mu.Unlock()
			if !busy {
				return
			}
		}
		t.Fatal("popup window not placed within 5 seconds")
	}

	// While the main window exists, a popup window that left the slot is put back
	{
		main := create("main window", slot)
		popup := create("popup window", slot)
		tr, it := newTracker(main, []uintptr{popup}, nil)
		move(popup, away)
		now := time.Now().UnixMilli()
		tr.tick(now, false)
		waitPopups(tr, it)
		if f := FrameRect(popup); f != away {
			t.Fatalf("put back before RestoreDelayMS had passed: %v", f)
		}
		tr.tick(now+RestoreDelayMS, false)
		waitPopups(tr, it)
		if f := FrameRect(popup); f != slot {
			t.Errorf("popup window not put back into the slot: %v, want %v", f, slot)
		}
		if f := FrameRect(main); f != slot {
			t.Errorf("main window was moved: %v", f)
		}
		if it.HWND != main {
			t.Errorf("the instance's window became 0x%X, want the main window 0x%X", it.HWND, main)
		}
		destroy(popup)
		destroy(main)
	}

	// The window left after the main window closed stays in the slot and is put back when it leaves
	{
		gotRestored, gotHwnd, gotEvents = nil, nil, nil
		main := create("main window", slot)
		popup := create("popup window", slot)
		tr, it := newTracker(main, []uintptr{popup}, nil)
		destroy(main)
		now := time.Now().UnixMilli()
		tr.tick(now, false)
		if it.HWND != popup {
			t.Fatalf("after the main window closed the instance's window is 0x%X, want the remaining 0x%X", it.HWND, popup)
		}
		if f := FrameRect(popup); f != slot {
			t.Errorf("remaining window was moved: %v", f)
		}
		// The registration is updated: HWND becomes the remaining window, the placement result keeps its position in
		// the slot (not treated as out of the slot, no restore)
		if len(gotRestored) != 1 || gotRestored[0] != (restored{1, slot, popup}) {
			t.Errorf("registration callbacks %+v, want one {1 %v 0x%X}", gotRestored, slot, popup)
		}
		if len(gotEvents) != 0 {
			t.Errorf("there should be no window events: %v", gotEvents)
		}
		tr.tick(now+RestoreDelayMS, false)
		if len(gotEvents) != 0 || len(gotRestored) != 1 {
			t.Errorf("a window in place was restored: events %v, registrations %+v", gotEvents, gotRestored)
		}
		// Moved away: put back into the slot after RestoreDelayMS
		move(popup, away)
		now = time.Now().UnixMilli()
		tr.tick(now, false)
		if f := FrameRect(popup); f != away {
			t.Fatalf("put back before RestoreDelayMS had passed: %v", f)
		}
		tr.tick(now+RestoreDelayMS, false)
		if f := FrameRect(popup); f != slot {
			t.Errorf("remaining window not put back into the slot: %v, want %v", f, slot)
		}
		if len(gotRestored) != 2 || gotRestored[1] != (restored{1, slot, popup}) {
			t.Errorf("restore callbacks %+v, want the second to be {1 %v 0x%X}", gotRestored, slot, popup)
		}
		if len(gotEvents) != 1 || gotEvents[0] != "restore" {
			t.Errorf("window events %v, want one restore", gotEvents)
		}
		destroy(popup)
	}

	// Windows that appear during Hold are not picked as the instance's window
	{
		gotRestored, gotHwnd, gotEvents = nil, nil, nil
		main := create("main window", slot)
		popup := create("popup window", slot)
		held := create("opened during Hold", away) // created last, on top of the Z order
		tr, it := newTracker(main, []uintptr{popup}, []uintptr{held})
		destroy(main)
		tr.tick(time.Now().UnixMilli(), false)
		if it.HWND != popup {
			t.Errorf("after the main window closed the instance's window is 0x%X, want the popup window 0x%X (not 0x%X from Hold)", it.HWND, popup, held)
		}
		if f := FrameRect(held); f != away {
			t.Errorf("window that appeared during Hold was moved: %v", f)
		}
		destroy(held)
		destroy(popup)
		// With only windows that are left alone remaining, the instance has no window to manage
		gotRestored, gotHwnd = nil, nil
		only := create("opened during Hold", away)
		main2 := create("main window", slot)
		tr, it = newTracker(main2, nil, []uintptr{only})
		destroy(main2)
		tr.tick(time.Now().UnixMilli(), false)
		if it.HWND != 0 || len(gotRestored)+len(gotHwnd) != 0 {
			t.Errorf("only windows that are left alone remain, but the instance's window is 0x%X, callbacks %+v %v, want none", it.HWND, gotRestored, gotHwnd)
		}
		if f := FrameRect(only); f != away {
			t.Errorf("window that is left alone was moved: %v", f)
		}
		destroy(only)
	}
}

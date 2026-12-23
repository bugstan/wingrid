package ui

// Tray: a hidden window and its message loop run on their own locked thread. Shell_NotifyIcon uses NOTIFYICON_VERSION_4 without
// NIF_SHOWTIP, so hovering drives the self-drawn popup panel through NIN_POPUPOPEN / NIN_POPUPCLOSE. The icon is added again after
// an Explorer restart (TaskbarCreated). The context menu follows light / dark. Confirm / Notify called from any goroutine are run
// on the UI thread.

import (
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
)

const (
	trayClass  = "WingridTray"
	popupClass = "WingridPopup"
	timerFresh = 1 // refresh every second while the popup panel is shown
	timerHover = 2 // while the popup panel is shown, check whether the mouse is still on the icon / panel
	hoverMS    = 100
	hideAfter  = 300 * time.Millisecond // how long after the mouse leaves the icon and the panel to hide it (leaves time to move from the icon to the panel)
)

// Tray is a running tray UI.
type Tray struct {
	tip  string
	logf func(string, ...any)
	ico  []byte
	snap func() Snapshot
	act  Actions

	tid        uint32
	hwnd       uintptr
	taskbarMsg uint32
	hIcon      uintptr // small tray icon
	hBig       uintptr // large icon for notifications and dialogs
	dark       bool
	pop        *popup

	anchor    point // icon position from the latest callback (wParam)
	iconHover bool  // between NIN_POPUPOPEN and NIN_POPUPCLOSE
	lastSeen  time.Time
	inMenu    bool

	mu     sync.Mutex
	queue  []func()
	exited chan struct{}
}

var (
	winMu   sync.Mutex
	windows = map[uintptr]*Tray{} // tray windows and popup panels -> their Tray
	wndCB   = syscall.NewCallback(wndProc)
	regOnce sync.Once
	regErr  error
)

// RunWith starts the tray: creates the hidden window on a new locked thread, adds the icon and runs the message loop; returns once
// the icon has been added. icon is the content of an .ico file (tray.ico). snap is called on the UI thread (every second while the
// popup panel is shown, once when the menu opens); it must return quickly, must not block and must not call Confirm / Close.
// The callbacks in act run in new goroutines.
func RunWith(icon []byte, snap func() Snapshot, act Actions, opt Options) (*Tray, error) {
	t := &Tray{tip: opt.Tip, logf: opt.Logf, ico: icon, snap: snap, act: act, exited: make(chan struct{})}
	ready := make(chan error, 1)
	go func() {
		runtime.LockOSThread() // never unlocked: the thread exits with the goroutine
		if err := t.init(); err != nil {
			ready <- err
			close(t.exited)
			return
		}
		ready <- nil
		var m msgT
		for {
			r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if int32(r) <= 0 {
				break
			}
			pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}
		t.cleanup()
		close(t.exited)
	}()
	if err := <-ready; err != nil {
		return nil, err
	}
	return t, nil
}

func registerClasses(inst uintptr) error {
	regOnce.Do(func() {
		arrow, _, _ := pLoadCursorW.Call(0, 32512)
		for _, c := range []struct {
			name  string
			style uint32
		}{{trayClass, 0}, {popupClass, csDropShadow}} {
			wc := wndClassEx{Style: c.style, WndProc: wndCB, Instance: inst, ClassName: u16(c.name), Cursor: arrow}
			wc.Size = uint32(unsafe.Sizeof(wc))
			if r, _, err := pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
				regErr = err
				return
			}
		}
	})
	return regErr
}

func (t *Tray) init() error {
	r, _, _ := pGetCurrentThreadId.Call()
	t.tid = uint32(r)
	inst, _, _ := pGetModuleHandleW.Call(0)
	if err := registerClasses(inst); err != nil {
		return fmt.Errorf(i18n.T("cannot register the window class: %v", "注册窗口类失败：%v"), err)
	}
	// An ordinary hidden top-level window (not HWND_MESSAGE): only these receive the TaskbarCreated and WM_SETTINGCHANGE broadcasts.
	h, _, err := pCreateWindowExW.Call(0, uintptr(unsafe.Pointer(u16(trayClass))), uintptr(unsafe.Pointer(u16("wingrid tray"))), 0, 0, 0, 0, 0, 0, 0, inst, 0)
	if h == 0 {
		return fmt.Errorf(i18n.T("cannot create the tray window: %v", "创建托盘窗口失败：%v"), err)
	}
	t.hwnd = h
	m, _, _ := pRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(u16("TaskbarCreated"))))
	t.taskbarMsg = uint32(m)
	winMu.Lock()
	windows[h] = t
	winMu.Unlock()

	dpi, _, _ := pGetDpiForSystem.Call()
	if dpi == 0 {
		dpi = 96
	}
	sm, _, _ := pGetSystemMetricsForDpi.Call(smCxSmIcon, dpi)
	lg, _, _ := pGetSystemMetricsForDpi.Call(smCxIcon, dpi)
	t.hIcon = iconHandle(t.ico, int(sm))
	t.hBig = iconHandle(t.ico, int(lg))
	t.applyTheme()
	pop, err2 := newPopup(t, inst)
	if err2 != nil {
		pDestroyWindow.Call(h)
		return err2
	}
	t.pop = pop
	if err := t.addIcon(); err != nil {
		pDestroyWindow.Call(pop.hwnd)
		pDestroyWindow.Call(h)
		t.cleanup()
		return err
	}
	return nil
}

// iconHandle creates an icon handle of the given size from .ico bytes (picks the closest image; the system scales it to size).
func iconHandle(ico []byte, size int) uintptr {
	es, err := ParseICO(ico)
	if err != nil {
		return 0
	}
	e := es[PickEntry(es, size)]
	h, _, _ := pCreateIconFromResEx.Call(uintptr(unsafe.Pointer(&e.Data[0])), uintptr(len(e.Data)), 1, 0x00030000, uintptr(size), uintptr(size), 0)
	return h
}

func (t *Tray) nid() *notifyIconData {
	n := &notifyIconData{HWnd: t.hwnd, ID: 1}
	n.Size = uint32(unsafe.Sizeof(*n))
	return n
}

// addIcon adds the tray icon and switches it to NOTIFYICON_VERSION_4. NIF_SHOWTIP is not set, so the system shows no tooltip and
// NIN_POPUPOPEN shows the popup panel instead. Returns an error if adding fails (when Explorer is busy, NIM_ADD may time out and
// report failure although the icon was added; a successful NIM_MODIFY then counts as added).
func (t *Tray) addIcon() error {
	n := t.nid()
	n.Flags = nifMessage | nifIcon | nifTip
	n.CallbackMsg, n.Icon = wmTrayCB, t.hIcon
	utf16Copy(n.Tip[:], t.tip)
	r1, _, e1 := pShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(n)))
	if r1 == 0 {
		if r, _, _ := pShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(n))); r == 0 {
			return fmt.Errorf(i18n.T("cannot add the tray icon: %v", "添加托盘图标失败：%v"), e1)
		}
	}
	n.Version = notifyIconVersion4
	r2, _, _ := pShellNotifyIconW.Call(nimSetVersion, uintptr(unsafe.Pointer(n)))
	t.logf("tray icon added (NIM_ADD %v), switched to version 4: %v", r1 != 0, r2 != 0)
	return nil
}

func (t *Tray) cleanup() {
	pShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(t.nid())))
	winMu.Lock()
	delete(windows, t.hwnd)
	if t.pop != nil {
		delete(windows, t.pop.hwnd)
	}
	winMu.Unlock()
	if t.pop != nil {
		t.pop.free()
	}
	for _, h := range []uintptr{t.hIcon, t.hBig} {
		if h != 0 {
			pDestroyIcon.Call(h)
		}
	}
	t.mu.Lock()
	t.queue = nil
	t.mu.Unlock()
}

func wndProc(hwnd uintptr, msg uint32, wp, lp uintptr) uintptr {
	winMu.Lock()
	t := windows[hwnd]
	winMu.Unlock()
	if t != nil {
		if t.pop != nil && hwnd == t.pop.hwnd {
			if r, ok := t.pop.proc(msg, wp, lp); ok {
				return r
			}
		} else if r, ok := t.proc(msg, wp, lp); ok {
			return r
		}
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, uintptr(msg), wp, lp)
	return r
}

// proc handles the messages of the tray window; false passes them on to DefWindowProc.
func (t *Tray) proc(msg uint32, wp, lp uintptr) (uintptr, bool) {
	if t.pop == nil { // initialization has not finished
		return 0, false
	}
	switch {
	case msg == wmTrayCB:
		x, y := getXY(wp)
		t.anchor = point{x, y}
		if loWord(lp) != 0x0200 { // mouse moves are too frequent to log
			t.logf("tray callback 0x%X (%d,%d)", loWord(lp), x, y)
		}
		switch loWord(lp) {
		case ninPopupOpen:
			t.iconHover = true
			t.lastSeen = time.Now()
			if !t.inMenu {
				t.pop.show()
			}
		case ninPopupClose:
			t.iconHover = false
			t.lastSeen = time.Now()
		case wmContextMenu, ninSelect, ninKeySelect:
			t.showMenu(x, y, true)
		}
		return 0, true
	case msg == wmCall:
		t.runQueue()
		return 0, true
	case msg == wmTimer:
		switch wp {
		case timerFresh:
			t.pop.refresh()
		case timerHover:
			t.checkHover()
		}
		return 0, true
	case msg == wmSettingChange:
		if lp != 0 && windowsString(lp) == "ImmersiveColorSet" {
			t.applyTheme()
			if t.pop.visible {
				t.pop.refresh()
			}
		}
		return 0, false
	case t.taskbarMsg != 0 && msg == t.taskbarMsg:
		if err := t.addIcon(); err != nil { // the icon is gone after an Explorer restart
			t.logf("after Explorer restart: %v", err)
		}
		return 0, true
	case msg == wmClose:
		t.pop.hide()
		pShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(t.nid())))
		pDestroyWindow.Call(t.pop.hwnd)
		pDestroyWindow.Call(t.hwnd)
		return 0, true
	case msg == wmDestroy:
		pPostQuitMessage.Call(0)
		return 0, true
	}
	return 0, false
}

// windowsString reads the null-terminated UTF-16 string lParam points to (at most 64 characters, only used to compare the area name
// of WM_SETTINGCHANGE).
func windowsString(p uintptr) string {
	s := unsafe.Slice(*(**uint16)(unsafe.Pointer(&p)), 64)
	for i, c := range s {
		if c == 0 {
			return syscall.UTF16ToString(s[:i])
		}
	}
	return syscall.UTF16ToString(s)
}

// checkHover renews the hover time while the mouse is on the icon or the panel, and hides the panel once it has been away longer
// than hideAfter.
func (t *Tray) checkHover() {
	var pt point
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	in := func(r geom.Rect, ok bool) bool {
		return ok && int(pt.X) >= r.X-2 && int(pt.X) < r.Right()+2 && int(pt.Y) >= r.Y-2 && int(pt.Y) < r.Bottom()+2
	}
	ir, iok := t.IconRect()
	if t.iconHover || in(t.pop.rect, t.pop.visible) || in(ir, iok) {
		t.lastSeen = time.Now()
		return
	}
	if time.Since(t.lastSeen) > hideAfter {
		t.pop.hide()
	}
}

// IconRect returns the rectangle of the tray icon on the screen (physical pixels); not available while the icon is in the collapsed
// overflow area.
func (t *Tray) IconRect() (geom.Rect, bool) {
	id := notifyIconIdentifier{HWnd: t.hwnd, ID: 1}
	id.Size = uint32(unsafe.Sizeof(id))
	var r rect
	if hr, _, _ := pShellNotifyIconGetRect.Call(uintptr(unsafe.Pointer(&id)), uintptr(unsafe.Pointer(&r))); hr != 0 {
		return geom.Rect{}, false
	}
	return geom.Rect{X: int(r.Left), Y: int(r.Top), W: int(r.Right - r.Left), H: int(r.Bottom - r.Top)}, true
}

// post queues a function to run on the UI thread (does not wait).
func (t *Tray) post(f func()) bool {
	select {
	case <-t.exited:
		return false
	default:
	}
	t.mu.Lock()
	t.queue = append(t.queue, f)
	t.mu.Unlock()
	r, _, _ := pPostMessageW.Call(t.hwnd, wmCall, 0, 0)
	return r != 0
}

// call runs f on the UI thread and waits for it; runs it directly if already on the UI thread; returns false if the tray is closed.
func (t *Tray) call(f func()) bool {
	if r, _, _ := pGetCurrentThreadId.Call(); uint32(r) == t.tid {
		f()
		return true
	}
	done := make(chan struct{})
	if !t.post(func() { f(); close(done) }) {
		return false
	}
	select {
	case <-done:
		return true
	case <-t.exited:
		return false
	}
}

func (t *Tray) runQueue() {
	t.mu.Lock()
	q := t.queue
	t.queue = nil
	t.mu.Unlock()
	for _, f := range q {
		f()
	}
}

// Notify shows a balloon notification (a system notification on Win11) with the wingrid icon. May be called from any goroutine.
func (t *Tray) Notify(title, text string) {
	t.post(func() {
		n := t.nid()
		n.Flags = nifInfo
		n.InfoFlags = niifUser | niifLargeIcon
		n.BalloonIcon = t.hBig
		utf16Copy(n.InfoTitle[:], title)
		utf16Copy(n.Info[:], text)
		pShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(n)))
	})
}

// Close removes the icon and ends the message loop by posting WM_CLOSE (delete the icon, destroy the windows -> WM_DESTROY ->
// PostQuitMessage). When called from another thread it returns after the loop has exited, waiting at most closeWait.
func (t *Tray) Close() {
	select {
	case <-t.exited:
		return
	default:
	}
	r, _, err := pPostMessageW.Call(t.hwnd, wmClose, 0, 0)
	if cur, _, _ := pGetCurrentThreadId.Call(); uint32(cur) == t.tid {
		return
	}
	if r == 0 {
		t.logf("tray close: posting WM_CLOSE failed (%v)", err)
		return
	}
	select {
	case <-t.exited:
	case <-time.After(closeWait):
		t.logf("tray close: message loop did not exit within %v, giving up", closeWait)
	}
}

// closeWait limits how long Close waits for the message loop to exit.
const closeWait = 3 * time.Second

// applyTheme chooses light or dark from the registry and applies it to the menu and the popup panel.
func (t *Tray) applyTheme() {
	v, ok := appsUseLightTheme()
	t.dark = ResolveDark(v, ok)
	setMenuTheme(t.hwnd)
	if t.pop != nil {
		t.pop.applyDark()
	}
}

// Undocumented uxtheme functions (by ordinal): 133 AllowDarkModeForWindow, 135 SetPreferredAppMode, 136 FlushMenuThemes.
var (
	uxOnce                            sync.Once
	uxAllowWindow, uxSetMode, uxFlush uintptr
)

func uxProcs() {
	uxOnce.Do(func() {
		h, err := syscall.LoadLibrary("uxtheme.dll")
		if err != nil {
			return
		}
		get := func(ord uintptr) uintptr {
			p, _, _ := pGetProcAddress.Call(uintptr(h), ord)
			return p
		}
		uxAllowWindow, uxSetMode, uxFlush = get(133), get(135), get(136)
	})
}

// setMenuTheme makes popup menus follow light / dark; if the calls fail, the default look stays.
func setMenuTheme(hwnd uintptr) {
	uxProcs()
	if uxSetMode == 0 || uxFlush == 0 {
		return
	}
	syscall.SyscallN(uxSetMode, 1) // AllowDark: follow the system
	if uxAllowWindow != 0 && hwnd != 0 {
		syscall.SyscallN(uxAllowWindow, hwnd, 1)
	}
	syscall.SyscallN(uxFlush)
}

// exec runs the callback of a menu command in a new goroutine.
func (t *Tray) exec(c Cmd) {
	a := t.act
	var f func()
	switch c.Kind {
	case CmdKeep:
		f = func() { a.Keep(c.Port, c.Keep) }
	case CmdHold:
		f = func() { a.Hold(c.Port) }
	case CmdRelease:
		f = func() { a.Release(c.Port) }
	case CmdPeek:
		f = func() { a.Peek(c.Port) }
	case CmdClose:
		f = func() { a.Close(c.Port) }
	case CmdYield:
		f = func() { a.Yield(c.Monitor) }
	case CmdReclaim:
		f = func() { a.Reclaim(c.Monitor) }
	case CmdPauseAll:
		f = a.PauseAll
	case CmdResumeAll:
		f = a.ResumeAll
	case CmdPlaceAll:
		f = a.PlaceAll
	case CmdReap:
		f = a.Reap
	case CmdOpenLog:
		f = a.OpenLog
	case CmdOpenDir:
		f = a.OpenDir
	case CmdCleanup:
		f = func() { a.Cleanup(c.Mode, c.Minutes) }
	case CmdQuit:
		f = a.Quit
	}
	go f()
}

func appendItems(h uintptr, items []MenuItem) {
	for _, it := range items {
		switch {
		case it.Separator:
			pAppendMenuW.Call(h, mfSeparator, 0, 0)
		case len(it.Sub) > 0:
			sub, _, _ := pCreatePopupMenu.Call()
			appendItems(sub, it.Sub)
			pAppendMenuW.Call(h, mfPopup, sub, uintptr(unsafe.Pointer(u16(it.Label))))
		default:
			f := uintptr(mfString)
			if it.Checked {
				f |= mfChecked
			}
			if it.Disabled || it.ID == 0 {
				f |= mfGrayed
			}
			pAppendMenuW.Call(h, f, uintptr(it.ID), uintptr(unsafe.Pointer(u16(it.Label))))
		}
	}
}

// showMenu opens the context menu at (x, y) (modal, runs the menu loop on the UI thread) and runs the callback of the chosen item.
// With fg set, the hidden window is made foreground first (required when the user clicks the tray icon, otherwise clicking outside
// the menu does not close it). Screenshot checks leave it unset so as not to interrupt the window in use.
func (t *Tray) showMenu(x, y int32, fg bool) {
	if t.inMenu {
		return
	}
	t.pop.hide()
	if x == 0 && y == 0 {
		var pt point
		pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
		x, y = pt.X, pt.Y
	}
	items, cmds := BuildMenu(t.snap())
	h, _, _ := pCreatePopupMenu.Call()
	appendItems(h, items)
	t.inMenu = true
	if fg {
		pSetForegroundWindow.Call(t.hwnd)
	}
	cmd, _, _ := pTrackPopupMenuEx.Call(h, tpmReturnCmd|tpmRightButton, uintptr(x), uintptr(y), t.hwnd, 0)
	t.inMenu = false
	pDestroyMenu.Call(h) // also destroys the submenus
	pPostMessageW.Call(t.hwnd, 0, 0, 0)
	if c, ok := cmds[int(cmd)]; ok {
		t.exec(c)
	}
}

// DebugPopup shows / hides the popup panel directly, without hovering (for screenshot checks through /debug/tray).
func (t *Tray) DebugPopup(show bool) {
	t.call(func() {
		if show {
			t.iconHover = true // not hidden when the mouse leaves, until DebugPopup(false)
			t.pop.show()
		} else {
			t.iconHover = false
			t.pop.hide()
		}
	})
}

// DebugMenu opens the context menu at the icon (or at the mouse if the icon position is not available), for screenshot checks through
// /debug/tray. It does not take the foreground or wait for the menu to close; close it with DebugEndMenu.
func (t *Tray) DebugMenu() {
	t.post(func() {
		x, y := int32(0), int32(0)
		if r, ok := t.IconRect(); ok {
			x, y = int32(r.X+r.W/2), int32(r.Y)
		}
		t.showMenu(x, y, false)
	})
}

// DebugEndMenu closes the open menu (for screenshot checks through /debug/tray).
func (t *Tray) DebugEndMenu() { t.post(func() { pEndMenu.Call() }) }

package winmgr

// Tracker runs WinEvent hooks and a message loop on its own locked thread and tracks the instance windows:
//   - it records move / resize / minimize / maximize events of the windows (callback OnEvent);
//   - when a window left its slot or was minimized or maximized, it waits RestoreDelayMS without new activity, then
//     restores it without activation and puts it back into the slot (except during Hold; callback OnRestored);
//   - it maintains WS_EX_NOACTIVATE (set again and counted if Chrome changes it back; not set during Peek);
//   - popup windows opened by the page with window.open are stacked with the main window in the same slot and are put
//     back too; after the main window closed it picks the instance's current window by geometry (PickWindow) and the
//     remaining window stays in the slot; DevTools, picture-in-picture and windows that appeared during Hold are left
//     alone (see popup.go);
//   - when an instance window becomes the foreground it calls OnForeground (which tells user mouse clicks, switches
//     via the taskbar / window switcher and activation by a program apart; the previous foreground window is passed
//     along as a clue to the source).
//
// Set / Remove may be called from any goroutine; callbacks run on the Tracker thread.

import (
	"maps"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/bugstan/wingrid/internal/geom"
)

var (
	pSetWinEventHook           = user32.NewProc("SetWinEventHook")
	pUnhookWinEvent            = user32.NewProc("UnhookWinEvent")
	pMsgWaitForMultipleObjects = user32.NewProc("MsgWaitForMultipleObjects")
	pPeekMessageW              = user32.NewProc("PeekMessageW")
	pTranslateMessage          = user32.NewProc("TranslateMessage")
	pDispatchMessageW          = user32.NewProc("DispatchMessageW")
)

const (
	eventSystemForeground     = 0x0003
	eventSystemMoveSizeStart  = 0x000A
	eventSystemMoveSizeEnd    = 0x000B
	eventSystemMinimizeStart  = 0x0016
	eventSystemMinimizeEnd    = 0x0017
	eventObjectShow           = 0x8002
	eventObjectLocationChange = 0x800B
	wineventOutOfContext      = 0x0000
	wineventSkipOwnProcess    = 0x0002
	qsAllInput                = 0x04FF
	pmRemove                  = 0x0001
	tickMS                    = 500
	styleScanMS               = 3000 // interval for adding WS_EX_NOACTIVATE to all browser windows of the instances
)

type tracked struct {
	Tracked
	port       int
	since      int64 // when it was first found to need a restore
	lastEvt    int64 // last window event
	lastSize   geom.Size
	stuckUntil int64
	reapplied  int
	popups     map[uintptr]*popupWin // popup windows of the instance (top-level browser windows opened by the page, other than the main window)
	ignored    map[uintptr]bool      // windows left alone: a UserWindow such as DevTools or picture-in-picture, and those that appeared during Hold (see ClassifyNew)
}

// popupWin is the placement state of a popup window.
type popupWin struct {
	since, lastEvt int64      // when it was first found out of the slot, last window event
	slot, placed   *geom.Rect // slot at the last placement and visible frame read back; nil if never placed
	busy           bool       // being placed on another goroutine
}

// Tracker tracks the instance windows.
type Tracker struct {
	cb        Callbacks
	mu        sync.Mutex
	items     map[int]*tracked
	quit      chan struct{}
	done      chan struct{}
	stopMouse func() // stops the low-level mouse hook and the foreground change hook (see mousehook_windows.go)
	// lastFg is the last window that became the foreground (the hook skips this process, so serve's own windows are
	// not included), the clue to the source of the next foreground event; read and written only on the Tracker thread
	lastFg fgRecord
	// popupDue means a new popup window waits to be placed: the SHOW event only registers it, and it is placed right
	// after this round of messages (SetWindowPos is not called in the WinEvent callback). Read and written only on
	// the Tracker thread
	popupDue bool
}

// fgRecord is a window that was the foreground: handle, class name and executable name of its process (read when it
// becomes the foreground, since the window may be destroyed later).
type fgRecord struct {
	hwnd       uintptr
	class, exe string
}

var current *Tracker // the WinEvent callback has to find the Tracker (only one per process)

// StartTracker starts the hooks and the message loop on a new locked thread. It returns an error if any of the
// WinEvent hooks, the low-level mouse hook or the foreground change hook cannot be installed (telling user clicks
// from activation by a program and giving the foreground back depend on the mouse hook and the foreground change
// records, so it does not run in a degraded mode).
func StartTracker(cb Callbacks) (*Tracker, error) {
	t := &Tracker{cb: cb, items: map[int]*tracked{}, quit: make(chan struct{}), done: make(chan struct{})}
	// The hook thread pumps messages as soon as the hooks are installed and reads current in the callback, so it must
	// be written before that thread starts; it is cleared again if the start fails
	current = t
	errc := make(chan error, 1)
	go t.loop(errc)
	if err := <-errc; err != nil {
		current = nil
		return nil, err
	}
	stop, err := startMouseHook()
	if err != nil {
		close(t.quit)
		<-t.done
		current = nil
		return nil, err
	}
	t.stopMouse = stop
	return t, nil
}

func (t *Tracker) logf(f string, a ...any) {
	if t.cb.Logf != nil {
		t.cb.Logf(f, a...)
	}
}

// Set registers or updates an instance (HWND 0 keeps the known window).
func (t *Tracker) Set(port int, info Tracked) {
	t.mu.Lock()
	defer t.mu.Unlock()
	it := t.items[port]
	if it == nil || it.PID != info.PID {
		it = &tracked{port: port}
		t.items[port] = it
	}
	hwnd := it.HWND
	it.Tracked = info
	if info.HWND == 0 {
		it.HWND = hwnd
	}
	if info.Hold {
		it.since = 0
	}
}

// RemoveIf stops tracking only if the port still tracks the process pid, so that a new instance reusing the port is
// not removed by mistake.
func (t *Tracker) RemoveIf(port int, pid uint32) {
	t.mu.Lock()
	if it := t.items[port]; it != nil && it.PID == pid {
		delete(t.items, port)
	}
	t.mu.Unlock()
}

// Close stops the hook thread.
func (t *Tracker) Close() {
	close(t.quit)
	<-t.done
	t.stopMouse()
}

var winEventCB = syscall.NewCallback(func(_ uintptr, event uint32, hwnd uintptr, idObject, idChild int32, _ uint32, at uint32) uintptr {
	if t := current; t != nil && idObject == 0 && idChild == 0 {
		t.onWinEvent(event, hwnd, at)
	}
	return 0
})

func (t *Tracker) loop(errc chan error) {
	runtime.LockOSThread()
	defer close(t.done)
	var hooks []uintptr
	for _, r := range [][2]uintptr{
		{eventSystemForeground, eventSystemForeground},
		{eventSystemMoveSizeStart, eventSystemMoveSizeEnd},
		{eventSystemMinimizeStart, eventSystemMinimizeEnd},
		{eventObjectShow, eventObjectShow},
		{eventObjectLocationChange, eventObjectLocationChange},
	} {
		h, _, err := pSetWinEventHook.Call(r[0], r[1], 0, winEventCB, 0, 0, wineventOutOfContext|wineventSkipOwnProcess)
		if h == 0 {
			errc <- err
			return
		}
		hooks = append(hooks, h)
	}
	defer func() {
		for _, h := range hooks {
			pUnhookWinEvent.Call(h)
		}
	}()
	errc <- nil
	var msg [48]byte
	var lastTick, lastScan int64
	for {
		select {
		case <-t.quit:
			return
		default:
		}
		pMsgWaitForMultipleObjects.Call(0, 0, 0, tickMS, qsAllInput)
		for {
			ok, _, _ := pPeekMessageW.Call(uintptr(unsafe.Pointer(&msg[0])), 0, 0, 0, pmRemove)
			if ok == 0 {
				break
			}
			pTranslateMessage.Call(uintptr(unsafe.Pointer(&msg[0])))
			pDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg[0])))
		}
		now := time.Now().UnixMilli()
		if t.popupDue {
			t.popupDue = false
			t.placeNewPopups(now)
		}
		if now-lastTick >= tickMS {
			t.tick(now, now-lastScan >= styleScanMS)
			lastTick = now
			if now-lastScan >= styleScanMS {
				lastScan = now
			}
		}
	}
}

func (t *Tracker) byHwnd(hwnd uintptr) *tracked {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, it := range t.items {
		if it.HWND == hwnd {
			return it
		}
	}
	return nil
}

func (t *Tracker) byPID(pid uint32) *tracked {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, it := range t.items {
		if it.PID == pid {
			return it
		}
	}
	return nil
}

// noActivateNow adds WS_EX_NOACTIVATE to a new window of an instance as soon as it appears (SHOW event) or a
// foreground event arrives, without waiting for the scan every styleScanMS (popup windows from window.open would
// otherwise get it only after about 3 seconds).
func (t *Tracker) noActivateNow(hwnd uintptr, pid uint32) {
	it := t.byPID(pid)
	if it == nil || it.Peek || !NoActivateCandidate(ReadWindow(hwnd).WinInfo) {
		return
	}
	if SetNoActivate(hwnd, true) {
		t.noteReapply(it, hwnd)
	}
}

// onWinEvent handles a WinEvent; at is when the event happened (dwmsEventTime, GetTickCount). Events arrive late
// while this thread is busy (such as auto-restore placing a window), so the source of a foreground change (last mouse
// click, last input) is always computed from at, not from the processing time.
func (t *Tracker) onWinEvent(event uint32, hwnd uintptr, at uint32) {
	if event == eventObjectShow {
		// SHOW is also sent for child windows (idObject is also OBJID_WINDOW); only top-level windows matter, since
		// placing a child window by screen coordinates would misplace it
		if root, _, _ := pGetAncestor.Call(hwnd, gaRoot); root != hwnd {
			return
		}
		var pid uint32
		pGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		if pid != 0 {
			t.noActivateNow(hwnd, pid)
			if t.addPopup(hwnd, pid) {
				t.popupDue = true
			}
		}
		return
	}
	if event == eventSystemForeground {
		var pid uint32
		pGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		prev := t.lastFg
		t.lastFg = fgRecord{hwnd: hwnd, class: className(hwnd), exe: processExe(pid)}
		if it := t.byPID(pid); it != nil && !it.Peek {
			t.noActivateNow(hwnd, pid)
		}
		if it := t.byPID(pid); it != nil && !it.Peek && t.cb.OnForeground != nil {
			src := FgSource{Prev: prev.hwnd, PrevClass: prev.class, PrevExe: prev.exe}
			src.InputAgoMS, src.InputMouse = lastInputAgoAt(at)
			src.Down, src.Up = lastClicksAt(at)
			t.cb.OnForeground(it.port, hwnd, src)
		}
		return
	}
	it := t.byHwnd(hwnd)
	if it == nil {
		t.notePopupEvent(event, hwnd)
		return
	}
	now := time.Now().UnixMilli()
	var kind string
	var rect *geom.Rect
	switch event {
	case eventSystemMoveSizeStart:
		kind = "movesize-start"
	case eventSystemMoveSizeEnd:
		kind = "movesize-end"
	case eventSystemMinimizeStart:
		kind = "minimize"
	case eventSystemMinimizeEnd:
		kind = "unminimize"
	case eventObjectLocationChange:
		if IsIconic(hwnd) {
			return
		}
		f := FrameRect(hwnd)
		size := geom.Size{W: f.W, H: f.H}
		t.mu.Lock()
		unchanged := it.lastSize == size && it.Placed != nil && *it.Placed == f
		prev := it.lastSize
		it.lastSize = size
		t.mu.Unlock()
		if unchanged {
			return // position unchanged (a title bar repaint etc. also triggers LOCATIONCHANGE), not an event
		}
		rect = &f
		switch {
		case IsZoomed(hwnd):
			kind = "maximize"
		case prev != (geom.Size{}) && prev != size:
			kind = "resize"
		default:
			kind = "move"
		}
	default:
		return
	}
	t.mu.Lock()
	it.lastEvt = now
	t.mu.Unlock()
	if t.cb.OnEvent != nil {
		t.cb.OnEvent(it.port, kind, rect)
	}
}

// tick makes the restore decisions and maintains WS_EX_NOACTIVATE.
func (t *Tracker) tick(now int64, scanAll bool) {
	t.mu.Lock()
	items := make([]*tracked, 0, len(t.items))
	for _, it := range t.items {
		items = append(items, it)
	}
	t.mu.Unlock()
	var wins []Window
	if scanAll {
		wins = ListWindows()
	}
	for _, it := range items {
		t.mu.Lock()
		cp := *it
		t.mu.Unlock()
		if cp.HWND == 0 || !IsWindow(cp.HWND) {
			// The instance's window has not been found yet (starting) or is closed (such as the main window closed
			// with a popup window remaining): pick the instance's current window by geometry (findWindow). If that is
			// a popup window already placed, its placement result is kept (stacked in the same slot as the main
			// window, not treated as out of the slot); the registered HWND and placement result are updated
			closed := cp.HWND
			t.mu.Lock()
			ignored := maps.Clone(it.ignored)
			t.mu.Unlock()
			slot, inSlot := geom.Rect{}, false
			if t.cb.SlotRect != nil {
				slot, inSlot = t.cb.SlotRect(cp.Slot)
			}
			h := findWindow(cp.PID, ignored, slot, inSlot)
			t.mu.Lock()
			it.HWND = h
			var placed *geom.Rect
			if h != 0 {
				f := FrameRect(h)
				it.lastSize = geom.Size{W: f.W, H: f.H}
				if p := it.popups[h]; p != nil && p.placed != nil {
					placed = p.placed
					it.Placed, cp.Placed = placed, placed
				}
				delete(it.popups, h)
			}
			t.mu.Unlock()
			if h == 0 {
				if closed != 0 {
					t.logf("port %d: window 0x%X closed, no window left to manage (DevTools, picture-in-picture and windows opened while held are left alone)", cp.port, closed)
				}
				continue
			}
			switch {
			case placed != nil && t.cb.OnRestored != nil:
				if closed != 0 {
					t.logf("port %d: window 0x%X closed, now tracking the window in slot %d: 0x%X", cp.port, closed, cp.Slot, h)
				}
				t.cb.OnRestored(cp.port, cp.Slot, *placed, h)
			case t.cb.OnHwnd != nil:
				t.cb.OnHwnd(cp.port, h)
			}
			cp.HWND = h
		}
		if !cp.Peek {
			if SetNoActivate(cp.HWND, true) {
				t.noteReapply(it, cp.HWND)
			}
			for _, w := range wins { // other browser windows of the instance (new windows, popup windows)
				if w.PID == cp.PID && w.HWND != cp.HWND && IsChromeWindow(w) && SetNoActivate(w.HWND, true) {
					t.noteReapply(it, w.HWND)
				}
			}
		}
		for _, w := range wins { // register popup windows whose SHOW event was missed
			if w.PID == cp.PID && w.Visible {
				t.addPopup(w.HWND, w.PID)
			}
		}
		t.keepPopups(it, cp, now)
		if cp.Hold || now < cp.stuckUntil {
			t.mu.Lock()
			it.since = 0
			t.mu.Unlock()
			continue
		}
		o := Observe{Iconic: IsIconic(cp.HWND), Zoomed: IsZoomed(cp.HWND), Frame: FrameRect(cp.HWND)}
		rect, ok := geom.Rect{}, false
		if t.cb.SlotRect != nil {
			rect, ok = t.cb.SlotRect(cp.Slot)
		}
		mis := !ok || Misplaced(o, rect, cp.Placed)
		t.mu.Lock()
		if !mis {
			it.since = 0
			t.mu.Unlock()
			continue
		}
		if it.since == 0 {
			it.since = now
		}
		last := max(it.since, it.lastEvt)
		t.mu.Unlock()
		if ShouldRestore(now, last, cp.Hold, mis) {
			t.restore(it, cp, now)
		}
	}
}

func (t *Tracker) noteReapply(it *tracked, h uintptr) {
	t.mu.Lock()
	it.reapplied++
	n := it.reapplied
	t.mu.Unlock()
	t.logf("port %d: set WS_EX_NOACTIVATE on window 0x%X (time %d)", it.port, h, n)
}

// restore restores the window without activation and puts it back into a slot: the previous slot if still free (not
// counting itself), otherwise the first free slot.
func (t *Tracker) restore(it *tracked, cp tracked, now int64) {
	t.mu.Lock()
	it.since = 0
	t.mu.Unlock()
	if t.cb.PickSlot == nil {
		return
	}
	own := map[uintptr]bool{cp.HWND: true}
	for _, w := range ListWindows() {
		if w.PID == cp.PID {
			own[w.HWND] = true
		}
	}
	slot, err := t.cb.PickSlot(cp.Slot, own)
	if err != nil {
		t.logf("port %d: cannot restore: %v", cp.port, err)
		t.mu.Lock()
		it.stuckUntil = now + 10000
		t.mu.Unlock()
		return
	}
	fg := MarkForeground()
	fr, br := PlaceMain(cp.HWND, slot.Rect)
	RestoreForeground(fg, []uint32{cp.PID})
	if br != nil {
		t.logf("port %d: restore to slot %d: %s", cp.port, slot.No, br)
	}
	t.mu.Lock()
	it.Slot, it.Placed, it.lastSize = slot.No, &fr, geom.Size{W: fr.W, H: fr.H}
	t.mu.Unlock()
	t.logf("port %d: restored to slot %d", cp.port, slot.No)
	if t.cb.OnRestored != nil {
		t.cb.OnRestored(cp.port, slot.No, fr, cp.HWND)
	}
	if t.cb.OnEvent != nil {
		t.cb.OnEvent(cp.port, "restore", &fr)
	}
}

// findWindow picks the current window of the instance pid by geometry (while starting, or after the registered window
// closed): like FindMainWindow, but it skips windows that are left alone (ignored and UserWindow) and prefers one in
// the instance's slot (inSlot means the slot is valid, see PickWindow); 0 when only windows that are left alone
// remain.
func findWindow(pid uint32, ignored map[uintptr]bool, slot geom.Rect, inSlot bool) uintptr {
	var ws []Window
	for _, w := range ListWindows() {
		if w.PID == pid && IsChromeWindow(w) {
			ws = append(ws, w)
		}
	}
	i := PickWindow(len(ws), func(i int) bool { return inSlot && geom.Occupies(ws[i].Frame, slot) },
		func(i int) bool { return ws[i].Iconic },
		func(i int) bool { return ignored[ws[i].HWND] || UserWindow(ws[i].WinInfo) })
	if i < 0 {
		return 0
	}
	return ws[i].HWND
}

// addPopup classifies a new window of the instance process pid (ClassifyNew; the lock is not held while reading
// window attributes): a popup window opened by the page is registered for placement; DevTools, picture-in-picture
// etc. and windows that appeared during Hold are recorded as left alone. While the main window has not been found,
// nothing is classified (the next scan catches up). It reports whether a new popup window was registered.
func (t *Tracker) addPopup(hwnd uintptr, pid uint32) bool {
	it := t.byPID(pid)
	if it == nil {
		return false
	}
	t.mu.Lock()
	main, hold, known := it.HWND, it.Hold, it.popups[hwnd] != nil || it.ignored[hwnd]
	t.mu.Unlock()
	if known || main == 0 {
		return false
	}
	w := ReadWindow(hwnd)
	kind := ClassifyNew(w.WinInfo, Owned(hwnd), hwnd == main, hold)
	if kind == NotPopup {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if it.HWND != main || it.popups[hwnd] != nil || it.ignored[hwnd] {
		return false
	}
	if kind != PopupStack {
		if it.ignored == nil {
			it.ignored = map[uintptr]bool{}
		}
		it.ignored[hwnd] = true
		why := "DevTools or topmost window"
		if kind == PopupHeld {
			why = "opened while held"
		}
		t.logf("port %d: new window 0x%X (%s, title %q), not stacked", it.port, hwnd, why, w.Title)
		return false
	}
	if it.popups == nil {
		it.popups = map[uintptr]*popupWin{}
	}
	it.popups[hwnd] = &popupWin{}
	t.logf("port %d: new popup window 0x%X", it.port, hwnd)
	return true
}

// notePopupEvent records when a popup window was moved / resized / minimized, so that putting it back waits for the
// user to finish; it does not count as a window event of the instance (main window and recordings are not affected).
func (t *Tracker) notePopupEvent(event uint32, hwnd uintptr) {
	switch event {
	case eventSystemMoveSizeStart, eventSystemMoveSizeEnd, eventSystemMinimizeStart, eventSystemMinimizeEnd, eventObjectLocationChange:
	default:
		return
	}
	now := time.Now().UnixMilli()
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, it := range t.items {
		if p := it.popups[hwnd]; p != nil {
			p.lastEvt = now
			return
		}
	}
}

// placeNewPopups places popup windows that were just registered and never placed, at once.
func (t *Tracker) placeNewPopups(now int64) {
	t.mu.Lock()
	items := make([]*tracked, 0, len(t.items))
	for _, it := range t.items {
		if len(it.popups) > 0 {
			items = append(items, it)
		}
	}
	t.mu.Unlock()
	for _, it := range items {
		t.mu.Lock()
		cp := *it
		t.mu.Unlock()
		t.keepPopups(it, cp, now)
	}
}

// keepPopups keeps an instance's popup windows stacked with the main window in the same slot: closed ones are
// removed, those never placed or whose slot changed are placed at once, those moved away are put back after
// RestoreDelayMS. Nothing moves during Hold (including while the user has brought the instance to the front).
// Placement runs on a separate goroutine (see placePopupAsync) so that the Tracker thread is not kept from handling
// foreground events.
func (t *Tracker) keepPopups(it *tracked, cp tracked, now int64) {
	t.mu.Lock()
	hs := make([]uintptr, 0, len(it.popups))
	for h := range it.popups {
		hs = append(hs, h)
	}
	for h := range it.ignored { // remove closed windows that were left alone, so that a reused handle is not mistaken for them
		if !IsWindow(h) {
			delete(it.ignored, h)
		}
	}
	t.mu.Unlock()
	if len(hs) == 0 {
		return
	}
	rect, ok := geom.Rect{}, false
	if t.cb.SlotRect != nil {
		rect, ok = t.cb.SlotRect(cp.Slot)
	}
	for _, h := range hs {
		w := ReadWindow(h)
		if h == cp.HWND || !IsWindow(h) || !w.Visible {
			t.mu.Lock()
			delete(it.popups, h)
			t.mu.Unlock()
			continue
		}
		if UserWindow(w.WinInfo) { // the title was still empty when it appeared and only now shows DevTools etc.: leave it alone from now on, do not move it
			t.mu.Lock()
			delete(it.popups, h)
			if it.ignored == nil {
				it.ignored = map[uintptr]bool{}
			}
			it.ignored[h] = true
			t.mu.Unlock()
			t.logf("port %d: popup window 0x%X is DevTools or a topmost window (title %q), no longer stacked", cp.port, h, w.Title)
			continue
		}
		if cp.Hold || !ok {
			continue
		}
		t.mu.Lock()
		p := it.popups[h]
		var c popupWin
		if p != nil {
			c = *p
		}
		t.mu.Unlock()
		if p == nil || c.busy {
			continue
		}
		o := Observe{Iconic: IsIconic(h), Zoomed: IsZoomed(h), Frame: FrameRect(h)}
		switch PlanPopup(o, rect, c.slot, c.placed) {
		case PopupInPlace:
			t.mu.Lock()
			p.since = 0
			t.mu.Unlock()
			continue
		case PopupLater:
			t.mu.Lock()
			if p.since == 0 {
				p.since = now
			}
			last := max(p.since, p.lastEvt)
			t.mu.Unlock()
			if !ShouldRestore(now, last, false, true) {
				continue
			}
		}
		t.mu.Lock()
		p.busy = true
		t.mu.Unlock()
		go t.placePopupAsync(p, h, cp.port, cp.PID, cp.Slot, rect, o.Frame)
	}
}

// placePopupAsync places the popup window into the slot rect without activation (cur is the visible frame before the
// placement) and records the result. Placing waits for the read-back (150 ms each time) and, across monitors, for the
// re-registration of the taskbar button (up to 3 seconds). On the Tracker thread this would pile up foreground
// events, and by the time they are handled the click would be more than 1 second old and be misjudged as a program
// taking the foreground; hence the separate goroutine, only one at a time per window (busy).
func (t *Tracker) placePopupAsync(p *popupWin, h uintptr, port int, pid uint32, slotNo int, rect, cur geom.Rect) {
	runtime.LockOSThread() // RestoreForeground attaches the input queue of the current thread
	defer runtime.UnlockOSThread()
	fg := MarkForeground()
	try := func(h uintptr, r geom.Rect) geom.Rect { return t.placePopupWindow(port, h, r, 1) }
	place := func(h uintptr, r geom.Rect) geom.Rect { return t.placePopupWindow(port, h, r, 5) }
	fr := placePopup(h, rect, cur, MonitorBounds, try, place)
	RestoreForeground(fg, []uint32{pid})
	slot := rect
	t.mu.Lock()
	p.slot, p.placed, p.since, p.busy = &slot, &fr, 0, false
	t.mu.Unlock()
	t.logf("port %d: popup window 0x%X placed into slot %d: %v", port, h, slotNo, fr)
}

// placePopupWindow places through the same path as PlaceWindow (re-registering the taskbar button across monitors),
// with at most tries attempts when the frame read back differs.
func (t *Tracker) placePopupWindow(port int, h uintptr, r geom.Rect, tries int) geom.Rect {
	fr, br := placeWindowTries(h, r, tries)
	if br != nil {
		t.logf("port %d: popup window 0x%X: %s", port, h, br)
	}
	return fr
}

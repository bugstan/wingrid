//go:build cgo

package winmgr

// Tracker on macOS. There are no window events of other processes without the accessibility permission, so every tick reads the windows of
// each instance over CDP and compares them with the last ones:
//   - changes of the main window are reported (OnEvent), and after RestoreDelayMS without changes it is put back into its slot;
//   - other windows opened by the page are stacked in the slot, as on Windows (popup.go);
//   - when all windows of an instance are closed, the browser is told to exit (on macOS Chrome keeps running without windows).
//
// The foreground is watched with a notification of the system: macOS cannot prevent a program from activating its app, so when an instance
// becomes active and the user did not cause it, the app that was active before is activated again. A page can cause this with window.open.

import (
	"os"
	"sync"
	"time"

	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/mac"
)

const (
	tickMS       = 500
	inputTickMS  = 25 // how often mouse and keyboard are sampled to recognize clicks and Command+Tab
	emptyTicks   = 3  // an instance without windows for this many ticks is closed
	stuckRetryMS = 10000
)

type tracked struct {
	Tracked
	port       int
	busy       bool // a check runs on its own goroutine
	since      int64
	lastEvt    int64
	stuckUntil int64
	last       *Window // main window at the last tick
	empty      int
	popups     map[uintptr]*popupWin
	ignored    map[uintptr]bool
}

// popupWin is the placement state of another window of the instance.
type popupWin struct {
	since        int64
	last         geom.Rect
	slot, placed *geom.Rect
}

// Tracker tracks the instance windows.
type Tracker struct {
	cb        Callbacks
	mu        sync.Mutex
	items     map[int]*tracked
	quit      chan struct{}
	wg        sync.WaitGroup
	activated chan uint32
	fg        fgState
}

// fgState is used only by the goroutine that watches the foreground.
type fgState struct {
	user       uint32 // the app that was active last without having been brought there by a program
	down, up   click
	switching  bool      // Command has been held since Command+Tab
	switchedAt time.Time // when Command was last held after Command+Tab
}

// click is a press or release of the left mouse button and what it hit.
type click struct {
	at    time.Time
	pid   uint32 // app of the ordinary window under the pointer
	owner string
	dock  bool
}

// StartTracker starts window tracking.
func StartTracker(cb Callbacks) (*Tracker, error) {
	t := &Tracker{cb: cb, items: map[int]*tracked{}, quit: make(chan struct{}), activated: make(chan uint32, 64)}
	t.fg.user = mac.Front()
	mac.OnActivated(func(pid uint32) {
		select {
		case t.activated <- pid:
		default:
		}
	})
	t.wg.Add(2)
	go t.watchWindows()
	go t.watchForeground()
	return t, nil
}

// Close stops tracking.
func (t *Tracker) Close() {
	mac.OnActivated(nil)
	close(t.quit)
	t.wg.Wait()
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
		it = &tracked{port: port, popups: map[uintptr]*popupWin{}, ignored: map[uintptr]bool{}}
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

// RemoveIf stops tracking only if the port still tracks pid.
func (t *Tracker) RemoveIf(port int, pid uint32) {
	t.mu.Lock()
	if it := t.items[port]; it != nil && it.PID == pid {
		delete(t.items, port)
	}
	t.mu.Unlock()
}

func (t *Tracker) watchWindows() {
	defer t.wg.Done()
	tick := time.NewTicker(tickMS * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-t.quit:
			return
		case <-tick.C:
		}
		t.mu.Lock()
		for _, it := range t.items {
			if !it.busy {
				it.busy = true
				// A browser that does not answer only delays its own check
				go func() {
					t.check(it)
					t.mu.Lock()
					it.busy = false
					t.mu.Unlock()
				}()
			}
		}
		t.mu.Unlock()
	}
}

// check looks at the windows of one instance once. Only one check runs per instance; the fields that Set changes are read under the lock.
func (t *Tracker) check(it *tracked) {
	t.mu.Lock()
	cp := it.Tracked
	t.mu.Unlock()
	b := browserOf(cp.PID)
	if b == nil {
		return
	}
	bw, err := b.refresh()
	if err != nil {
		return // busy or exiting; the exit is noticed through the process
	}
	if len(bw) == 0 {
		if it.empty++; it.empty == emptyTicks {
			t.logf("port %d: all windows are closed, closing the browser", it.port)
			_ = cdpCall(b.c, "Browser.close", nil, nil)
		}
		return
	}
	it.empty = 0
	now := time.Now().UnixMilli()
	wins := make([]Window, len(bw))
	index := map[uintptr]int{}
	for i, w := range bw {
		wins[i] = b.window(w)
		index[wins[i].HWND] = i
	}
	slot, inSlot := geom.Rect{}, false
	if t.cb.SlotRect != nil {
		slot, inSlot = t.cb.SlotRect(cp.Slot)
	}

	mi, ok := index[cp.HWND]
	if !ok {
		mi = PickWindow(len(wins), func(i int) bool { return inSlot && geom.Occupies(wins[i].Frame, slot) },
			func(i int) bool { return wins[i].Iconic },
			func(i int) bool { return it.ignored[wins[i].HWND] || UserWindow(wins[i].WinInfo) })
		if mi < 0 {
			return
		}
		h := wins[mi].HWND
		t.logf("port %d: now tracking window 0x%X", it.port, h)
		if p := it.popups[h]; p != nil && p.placed != nil {
			cp.Placed = p.placed
		}
		delete(it.popups, h)
		it.last = nil
		t.mu.Lock()
		it.HWND, it.Placed = h, cp.Placed
		t.mu.Unlock()
		cp.HWND = h
		if t.cb.OnHwnd != nil {
			t.cb.OnHwnd(it.port, h)
		}
	}
	main := wins[mi]
	if kind := windowChange(it.last, main, cp.Placed); kind != "" {
		it.lastEvt = now
		if t.cb.OnEvent != nil {
			fr := main.Frame
			t.cb.OnEvent(it.port, kind, &fr)
		}
	}
	it.last = &main

	for h := range it.ignored {
		if _, ok := index[h]; !ok {
			delete(it.ignored, h)
		}
	}
	for h := range it.popups {
		if _, ok := index[h]; !ok {
			delete(it.popups, h)
		}
	}
	for _, w := range wins {
		if w.HWND != cp.HWND {
			t.checkPopup(it, cp, w, slot, inSlot, now)
		}
	}

	o := Observe{Iconic: main.Iconic, Zoomed: main.Zoomed, Frame: main.Frame}
	if cp.Hold || now < it.stuckUntil || inSlot && !Misplaced(o, slot, cp.Placed) {
		it.since = 0
		return
	}
	if it.since == 0 {
		it.since = now
	}
	if ShouldRestore(now, max(it.since, it.lastEvt), cp.Hold, true) {
		it.since = 0
		t.restore(it, cp, wins, now)
	}
}

// windowChange names the change of the main window since the last tick; empty if there is none or it is the result of a placement.
func windowChange(last *Window, cur Window, placed *geom.Rect) string {
	switch {
	case last == nil:
		return ""
	case cur.Iconic != last.Iconic:
		if cur.Iconic {
			return "minimize"
		}
		return "unminimize"
	case cur.Zoomed && !last.Zoomed:
		return "maximize"
	case cur.Frame == last.Frame || placed != nil && cur.Frame == *placed:
		return ""
	case cur.Frame.W != last.Frame.W || cur.Frame.H != last.Frame.H:
		return "resize"
	}
	return "move"
}

// checkPopup keeps another window of the instance stacked in the slot. DevTools and windows opened during Hold are left alone.
func (t *Tracker) checkPopup(it *tracked, cp Tracked, w Window, slot geom.Rect, inSlot bool, now int64) {
	if it.ignored[w.HWND] {
		return
	}
	p := it.popups[w.HWND]
	if UserWindow(w.WinInfo) || p == nil && cp.Hold {
		delete(it.popups, w.HWND)
		it.ignored[w.HWND] = true
		t.logf("port %d: new window 0x%X (DevTools or opened while held), not stacked", it.port, w.HWND)
		return
	}
	if p == nil {
		p = &popupWin{}
		it.popups[w.HWND] = p
		t.logf("port %d: new popup window 0x%X", it.port, w.HWND)
	}
	moving := p.last != w.Frame
	p.last = w.Frame
	if cp.Hold || !inSlot {
		return
	}
	switch PlanPopup(Observe{Iconic: w.Iconic, Zoomed: w.Zoomed, Frame: w.Frame}, slot, p.slot, p.placed) {
	case PopupInPlace:
		p.since = 0
		return
	case PopupLater:
		if p.since == 0 || moving {
			p.since = now
		}
		if !ShouldRestore(now, p.since, false, true) {
			return
		}
	}
	fr, _ := PlaceMain(w.HWND, slot)
	p.slot, p.placed, p.last, p.since = &slot, &fr, fr, 0
	t.logf("port %d: popup window 0x%X placed into slot %d: %v", it.port, w.HWND, cp.Slot, fr)
}

// restore puts the main window back into a slot: the previous one if still free, otherwise the first free one.
func (t *Tracker) restore(it *tracked, cp Tracked, wins []Window, now int64) {
	if t.cb.PickSlot == nil {
		return
	}
	own := map[uintptr]bool{}
	for _, w := range wins {
		own[w.HWND] = true
	}
	slot, err := t.cb.PickSlot(cp.Slot, own)
	if err != nil {
		t.logf("port %d: cannot restore: %v", it.port, err)
		it.stuckUntil = now + stuckRetryMS
		return
	}
	fr, _ := PlaceMain(cp.HWND, slot.Rect)
	t.mu.Lock()
	it.Slot, it.Placed = slot.No, &fr
	t.mu.Unlock()
	t.logf("port %d: restored to slot %d", it.port, slot.No)
	if t.cb.OnRestored != nil {
		t.cb.OnRestored(it.port, slot.No, fr, cp.HWND)
	}
	if t.cb.OnEvent != nil {
		t.cb.OnEvent(it.port, "restore", &fr)
	}
}

func (t *Tracker) byPID(pid uint32) (port int, peek, ok bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, it := range t.items {
		if it.PID == pid {
			return it.port, it.Peek, true
		}
	}
	return 0, false, false
}

func (t *Tracker) watchForeground() {
	defer t.wg.Done()
	tick := time.NewTicker(inputTickMS * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-t.quit:
			return
		case pid := <-t.activated:
			t.fg.sample(mac.ReadInput(), time.Now(), hit)
			t.onActivated(pid)
		case <-tick.C:
			t.mu.Lock()
			n := len(t.items)
			t.mu.Unlock()
			if n > 0 {
				t.fg.sample(mac.ReadInput(), time.Now(), hit)
			}
		}
	}
}

// onActivated handles an app that became active.
func (t *Tracker) onActivated(pid uint32) {
	if pid == uint32(os.Getpid()) {
		return // our own dialog; it gives the foreground back itself
	}
	port, peek, ok := t.byPID(pid)
	if !ok || peek {
		t.fg.user = pid
		return
	}
	h := appHandle(pid)
	src := t.fg.source(pid, h, time.Now())
	if ClickedOn(src, h) || TaskbarClick(src) || ShellSwitch(src) || pid == t.fg.user {
		t.fg.user = pid
	} else {
		prev := t.fg.user
		start := time.Now()
		ok := giveBack(pid, prev)
		t.logf("port %d: the instance became active without the user, activated PID %d again: %v (%d ms)", port, prev, ok, time.Since(start).Milliseconds())
	}
	if t.cb.OnForeground != nil {
		t.cb.OnForeground(port, h, src)
	}
}

// sample records new clicks and Command+Tab. hitTest tells what is at a position.
func (s *fgState) sample(in mac.Input, now time.Time, hitTest func(x, y int) click) {
	for _, c := range []struct {
		ago int64
		to  *click
	}{{in.DownAgoMS, &s.down}, {in.UpAgoMS, &s.up}} {
		at := now.Add(-time.Duration(c.ago) * time.Millisecond)
		// The same click is measured again in every sample, with a few milliseconds of difference
		if c.ago <= UserClickMS && at.Sub(c.to.at) > 10*time.Millisecond {
			*c.to = hitTest(in.X, in.Y)
			c.to.at = at
		}
	}
	s.switching = in.Cmd && (s.switching || in.Tab)
	if s.switching {
		s.switchedAt = now
	}
}

const (
	dockLayer = 20  // kCGDockWindowLevel; the Dock has one transparent window that covers its whole display
	dockDepth = 150 // no Dock is deeper than this (points)
)

func hit(x, y int) click { return hitAt(x, y, mac.Displays(), mac.Windows()) }

// hitAt finds the app of the ordinary window at a position, or the Dock.
func hitAt(x, y int, displays []mac.Display, windows []mac.Window) click {
	p := geom.Rect{X: x, Y: y, W: 1, H: 1}
	on := func(r geom.Rect) bool { return geom.Intersect(p, r).Area() > 0 }
	atEdge := false
	for _, d := range displays {
		b, w := rectOf(d.Bounds), rectOf(d.Work)
		if !on(b) {
			continue
		}
		if !on(w) && y >= w.Y {
			return click{owner: dockName, dock: true}
		}
		// A Dock that hides automatically takes nothing from the work area
		hides := w.X == b.X && w.Right() == b.Right() && w.Bottom() == b.Bottom()
		atEdge = hides && (x < b.X+dockDepth || x >= b.Right()-dockDepth || y >= b.Bottom()-dockDepth)
	}
	for _, w := range windows {
		if w.Alpha == 0 || !on(rectOf(w.Bounds)) {
			continue
		}
		// The window of a Dock that hides automatically exists only while the Dock is shown
		if w.Layer == dockLayer && atEdge {
			return click{owner: dockName, dock: true}
		}
		if w.Layer == 0 {
			return click{pid: w.PID, owner: w.Owner}
		}
	}
	return click{}
}

// Names used as window classes in FgSource.
const (
	dockName     = "Dock"
	appSwitcher  = "AppSwitcher"
	appSwitchFor = 400 * time.Millisecond // the app becomes active right after Command is released
)

// source describes how the instance pid, whose window handle is h, became active.
func (s *fgState) source(pid uint32, h uintptr, now time.Time) FgSource {
	conv := func(c click, down bool) MouseClick {
		if c.at.IsZero() {
			return MouseClick{AgoMS: -1}
		}
		m := MouseClick{AgoMS: now.Sub(c.at).Milliseconds(), Down: down, Root: uintptr(c.pid), Exe: c.owner}
		if c.pid == pid {
			m.Root = h
		}
		if c.dock {
			m.Class = dockName
		}
		return m
	}
	src := FgSource{Prev: uintptr(s.user), InputAgoMS: -1, Down: conv(s.down, true), Up: conv(s.up, false)}
	if s.user == pid {
		src.Prev = h
	}
	if ago := now.Sub(s.switchedAt); ago <= appSwitchFor {
		src.PrevClass, src.InputAgoMS = appSwitcher, ago.Milliseconds()
	}
	return src
}

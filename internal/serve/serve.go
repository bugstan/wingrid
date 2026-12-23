// Package serve is the resident process of wingrid. It holds the state (in memory; the cleanup settings, yielded monitors, primary monitor openings and the Chrome version
// are written atomically to state.json in the run directory), offers the control API (127.0.0.1:9530), launches, places and reaps Chrome instances
// with a CDP proxy for each, tracks windows (auto-restore, WS_EX_NOACTIVATE, foreground watch), handles system events (relayout on monitor changes,
// recordings invalidated by a locked session or a screen that is off, keep-awake) and shows the tray UI (internal/ui; the menu bar icon on macOS).
// It ends only through "Quit" in the tray or serve-stop (confirmed first; all instances close with it).
package serve

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/chromeproc"
	"github.com/bugstan/wingrid/internal/config"
	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/layout"
	"github.com/bugstan/wingrid/internal/lease"
	"github.com/bugstan/wingrid/internal/osutil"
	"github.com/bugstan/wingrid/internal/state"
	"github.com/bugstan/wingrid/internal/syswatch"
	"github.com/bugstan/wingrid/internal/ui"
	"github.com/bugstan/wingrid/internal/winmgr"
)

// liveInst is the runtime of an instance held by serve (process handle and CDP connection).
type liveInst struct {
	port     int
	pid      uint32
	created  int64
	proc     *chromeproc.Process
	link     *proxyLink // nil for an adopted instance
	leaseID  string     // service lease ID (written when the lease of a /start with lease is registered); empty without a lease; guarded by server.mu
	stopping bool       // the closing side (closeExpectedInstance) has taken over the exit receipt; guarded by server.mu
	expected bool       // the exit was caused by stop / close / reap or by cleaning up a failed start (no "exited unexpectedly" notification); guarded by server.mu
}

// notifier is what serve needs from the tray UI (implemented by *ui.Tray).
type notifier interface {
	Notify(title, text string)
	Confirm(title, text string, details []string, okText string) bool
	Close()
}

type server struct {
	store     *state.Store
	api       *api.Server
	leases    *lease.Table // service leases (expiry, renewal, single-flight close and receipts)
	tracker   *winmgr.Tracker
	ui        notifier
	log       *osutil.RotatingLog
	logMu     sync.Mutex
	startedAt int64
	build     string

	mu        sync.Mutex
	live      map[int]*liveInst
	slots     []geom.Slot // currently usable slots (recomputed after monitor changes)
	allSlots  []geom.Slot
	notices   []string // recent notices
	pending   map[int][]state.Event
	cdpStats  map[int]map[string]int
	fgNoted   map[int]int64
	fgFunc    func() uintptr // returns the current foreground window; nil uses winmgr.Foreground (injected by tests)
	audio     map[int]chan struct{}
	closing   map[int]bool // orphan instances being closed
	starting  map[int]bool // starting ports (/start, from port allocation to the return): not orphans, not reaped, not allocated again
	keepOn    bool
	keepErr   string // why the last keep-awake request failed (the same error is logged once)
	lockProbe func() // tests only: called in each round of /lock after the instance check and before acquiring (reproduces the race deterministically); nil in production

	// sys is the live session state (session locked, screen off); nil if the system event watcher did not start. Written before the control API listens, read-only afterwards
	sys *syswatch.Status

	uiMu    sync.Mutex // tray data cache
	uiCache ui.Snapshot
	uiAt    time.Time
	uiBusy  bool

	lifecycle lifecycle
	// layoutMu serializes every path that changes slots (relayout after monitor changes, moves on yield / reclaim, retries of waiting moves, slot choice of
	// window tracking for restores, queue grants, place / placeAll). Each path takes its snapshot, plans and writes the registrations back under the lock;
	// otherwise paths choosing from old snapshots could put two instances into one slot
	layoutMu     sync.Mutex
	appliedSlots []geom.Slot // layout of the last finished relayout; ordinary snapshots do not overwrite it
	startMu      sync.Mutex
	allocq       *allocQueue  // instance allocation queue (FIFO, group requests on one monitor, refresh rate constraint)
	displays     displayWatch // debounced watch for changes of the monitor settings (including refresh rate); used only in loop
	quit         chan struct{}
	quitMu       sync.Once
}

func nowMS() int64 { return time.Now().UnixMilli() }

func (s *server) logf(format string, a ...any) {
	line := logLine(time.Now(), os.Getpid(), fmt.Sprintf(format, a...))
	s.logMu.Lock()
	defer s.logMu.Unlock()
	if s.log != nil {
		s.log.Write([]byte(line))
	} else {
		os.Stderr.WriteString(line)
	}
}

// notify shows a tray notification and adds it to the recent notices.
func (s *server) notify(n state.Notice) {
	s.logf("notification: %s: %s", n.Title, n.Text)
	s.mu.Lock()
	s.notices = append(s.notices, time.Now().Format("15:04 ")+n.Title+i18n.T(": ", "：")+n.Text)
	if len(s.notices) > 3 {
		s.notices = s.notices[len(s.notices)-3:]
	}
	s.mu.Unlock()
	if s.ui != nil {
		s.ui.Notify(n.Title, n.Text)
	}
}

func (s *server) addPending(port int, e state.Event) {
	s.mu.Lock()
	s.pending[port] = append(s.pending[port], e)
	s.mu.Unlock()
}

func (s *server) proxyNote(port int, kind, action string) {
	s.mu.Lock()
	if s.cdpStats[port] == nil {
		s.cdpStats[port] = map[string]int{}
	}
	s.cdpStats[port][kind]++
	if action != "inject" {
		s.pending[port] = append(s.pending[port], state.Event{T: nowMS(), Kind: "cdp:" + kind})
	}
	s.mu.Unlock()
}

// flushPending merges the buffered window events and proxy counters into the registrations in memory (once a second; dragging produces too many events to lock and check for each one).
func (s *server) flushPending() {
	s.mu.Lock()
	pending, stats := s.pending, s.cdpStats
	s.pending, s.cdpStats = map[int][]state.Event{}, map[int]map[string]int{}
	s.mu.Unlock()
	if len(pending) == 0 && len(stats) == 0 {
		return
	}
	_ = s.store.Update(func(st *state.State) bool {
		for port, evs := range pending {
			if in := st.Get(port); in != nil {
				for _, e := range evs {
					in.AddEvent(e)
				}
			}
		}
		for port, m := range stats {
			if in := st.Get(port); in != nil {
				if in.CDP == nil {
					in.CDP = map[string]int{}
				}
				for k, n := range m {
					in.CDP[k] += n
				}
			}
		}
		return true
	})
}

func (s *server) currentSlots() ([]geom.Slot, []geom.Slot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.slots, s.allSlots
}

// yieldState returns the explicitly yielded monitors and the primary monitor opened by reclaim.
func (s *server) yieldState() (yielded, primaryOpen []string) {
	s.store.View(func(st *state.State) {
		yielded = append(yielded, st.Yielded...)
		primaryOpen = append(primaryOpen, st.PrimaryOpen...)
	})
	return yielded, primaryOpen
}

// snapshot takes a snapshot (without the slots on yielded monitors and on a primary monitor that is not open) and updates the cached slots.
func (s *server) snapshot() (*winmgr.Snapshot, error) {
	yielded, open := s.yieldState()
	snap, err := winmgr.Take(yielded, open)
	if err != nil {
		return nil, err
	}
	// The primary monitor changed (docking, replugging, changed in the system): the opening recorded by reclaim for the old one is void and the primary
	// monitor is yielded by default again (also removed from state.json); like yield, move away the instances whose slots are still on it.
	// PrunePrimaryOpen voids nothing when the identity of the primary monitor cannot be read this time (see its comment).
	if pruned := layout.PrunePrimaryOpen(snap.Mons, open); len(pruned) != len(open) {
		var dropped []string
		_ = s.store.Update(func(st *state.State) bool {
			now := layout.PrunePrimaryOpen(snap.Mons, st.PrimaryOpen)
			if len(now) == len(st.PrimaryOpen) {
				return false
			}
			dropped = append(dropped, st.PrimaryOpen...)
			st.PrimaryOpen = now
			return true
		})
		if len(dropped) > 0 {
			s.logf("the primary monitor is no longer the one that was opened: dropped opening record %v, primary monitor yielded by default again (reclaim it if needed)", dropped)
			// The move takes another snapshot and must not run synchronously here (the caller may hold layoutMu)
			go s.evacuateAfterPrune()
		}
	}
	s.cacheSlots(snap)
	s.store.View(func(st *state.State) { snap.Reserved = reservations(snap, st) })
	if s.allocq != nil {
		// Slots allocated to instances that are not registered yet count as occupied too (PID 0)
		for slot := range s.allocq.pendingSlots() {
			snap.Reserved = append(snap.Reserved, winmgr.Reservation{Slot: slot})
		}
	}
	return snap, nil
}

// reservations lists the slots of registered instances that are still running as occupied: slot selection cannot see a window that is minimized or on another virtual desktop and would allocate its slot twice.
func reservations(snap *winmgr.Snapshot, st *state.State) []winmgr.Reservation {
	var out []winmgr.Reservation
	for _, in := range st.Sorted() {
		if in.Slot == 0 {
			continue
		}
		if _, ok := snap.InstanceOf(in.PID); !ok {
			continue
		}
		if _, ok := geom.FindSlot(snap.Slots, in.Slot); !ok {
			continue
		}
		out = append(out, winmgr.Reservation{Slot: in.Slot, PID: in.PID})
	}
	return out
}

func (s *server) cacheSlots(snap *winmgr.Snapshot) {
	s.mu.Lock()
	s.slots, s.allSlots = snap.Slots, snap.AllSlots
	s.mu.Unlock()
}

// redirectStderr redirects standard error, where the Go runtime writes panic stacks, to a file: serve runs detached from any console, so crash output would be lost otherwise.
func redirectStderr(path string) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	osutil.SetStderr(f)
	fmt.Fprintf(f, "---- serve started %s (PID %d)\n", time.Now().Format("2006-01-02 15:04:05"), os.Getpid())
}

// Run is the serve subcommand; it returns when serve quits.
func Run() (err error) {
	winmgr.InitDPI()
	if (api.Client{}).Running() {
		return nil // serve is already running
	}
	dir := config.Dir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	s := &server{
		startedAt: nowMS(), live: map[int]*liveInst{}, pending: map[int][]state.Event{},
		cdpStats: map[int]map[string]int{}, fgNoted: map[int]int64{}, audio: map[int]chan struct{}{}, closing: map[int]bool{}, starting: map[int]bool{}, quit: make(chan struct{}),
		allocq: newAllocQueue(),
	}
	if exe, err := os.Executable(); err == nil {
		if fi, err := os.Stat(exe); err == nil {
			s.build = fi.ModTime().Format("2006-01-02 15:04:05")
		}
	}
	redirectStderr(filepath.Join(dir, "serve-crash.log"))
	if lg, err := osutil.OpenRotating(filepath.Join(dir, "serve.log"), 1<<20, 3); err == nil {
		s.log = lg
		defer lg.Close()
	}
	// Write the reason of a failed start to serve.log, from which Start reports it (serve is detached, a returned error only reaches serve-crash.log)
	defer func() {
		if err != nil {
			s.logf("%s%v", serveStartFailMark, err)
		}
	}()
	store, err := state.Open(filepath.Join(dir, "state.json"), winmgr.ProcessAlive)
	if err != nil {
		return err
	}
	s.store = store
	s.api = api.NewServer()
	s.leases = s.newLeases()
	defer s.leases.Shutdown()
	s.routes()
	s.logf("serve starting (%s, PID %d, build %s), parent process chain: %v", Version(), os.Getpid(), s.build, winmgr.ProcChain(uint32(os.Getpid())))
	if d := config.Dev.String(); d != "" {
		s.logf("%s", d)
	}
	snap, err := s.snapshot()
	if err != nil {
		return err
	}
	s.layoutMu.Lock()
	s.appliedSlots = snap.AllSlots
	s.layoutMu.Unlock()
	// The polling baseline of the monitor settings comes from the same snapshot as the applied layout, so a monitor change before the first periodic check in loop is also noticed and laid out (loop has not started, no concurrency)
	s.displays.observe(snap.Mons, nowMS())
	tr, err := winmgr.StartTracker(winmgr.Callbacks{
		OnEvent: func(port int, kind string, rect *geom.Rect) {
			s.addPending(port, state.Event{T: nowMS(), Kind: kind, Rect: rect})
		},
		OnRestored: func(port, slot int, fr geom.Rect, hwnd uintptr) {
			_ = s.store.Update(func(st *state.State) bool {
				if in := st.Get(port); in != nil {
					in.Slot, in.Placed, in.HWND = slot, &fr, winmgr.HwndStr(hwnd)
					return true
				}
				return false
			})
		},
		OnHwnd: func(port int, hwnd uintptr) {
			_ = s.store.Update(func(st *state.State) bool {
				if in := st.Get(port); in != nil && in.HWND != winmgr.HwndStr(hwnd) {
					in.HWND = winmgr.HwndStr(hwnd)
					return true
				}
				return false
			})
		},
		OnForeground: s.onForeground,
		SlotRect: func(no int) (geom.Rect, bool) {
			slots, _ := s.currentSlots()
			sl, ok := geom.FindSlot(slots, no)
			return sl.Rect, ok
		},
		PickSlot: s.pickRestoreSlot,
		Logf:     s.logf,
	})
	if err != nil {
		return fmt.Errorf(i18n.T("window tracking failed to start: %w", "窗口跟踪启动失败：%w"), err)
	}
	s.tracker = tr
	defer func() { s.logf("closing window tracking"); tr.Close() }()
	tray, err := s.startUI()
	if err != nil {
		return err
	}
	s.ui = tray
	defer func() { s.logf("closing the tray"); s.ui.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Start the system event watcher before the control API: /events and /status include the live session state from the first request on
	evs, sys, werr := syswatch.Watch(ctx)
	if werr != nil {
		s.logf("system event watcher failed to start: %v", werr)
	} else {
		s.sys = sys
		if sys.InitErr != nil {
			s.logf("cannot read whether the session is locked at startup (%v), assuming it is not; corrected by the next lock / unlock notification", sys.InitErr)
		}
		st := sys.Get()
		s.logf("session state: locked %v, screen off %v", st.Locked, st.ScreenOff)
	}
	// Listen on the control API only after window tracking (with its hooks) and the tray are up: a reachable /health means that serve is ready
	if err := s.api.Listen(api.Addr); err != nil {
		s.logf("control API failed to listen on %s (is serve already running?): %v", api.Addr, err)
		return nil
	}
	defer s.api.Close()
	s.logf("control API %s ready", api.Addr)
	if evs != nil {
		go s.watchSystem(ctx, evs)
	}
	s.adoptExisting()
	go s.allocLoop()
	go s.leases.Run()
	s.loop()
	// Close the control API first: no requests are accepted while quitting, and callers can tell from /health that serve has quit.
	_ = s.api.Close()
	s.shutdown()
	// The Close calls of the modules run through the defers. One of them once hung and the process stayed (control API still up, periodic tasks stopped).
	// The watchdog guarantees the exit: if quitting takes more than 5 seconds, log it and end the process (pipe-mode instances were already closed in shutdown).
	time.AfterFunc(5*time.Second, func() {
		s.logf("quit timed out: modules did not close within 5 seconds, ending the process")
		os.Exit(0)
	})
	return nil
}

// loop runs the periodic tasks: every second merge window events; every 3 seconds check the instances (close orphans), sync tracking, move waiting
// instances and keep the screen on; every 30 seconds sample tab activity.
// serve is resident: once started on demand it runs until "Quit" in the tray or serve-stop (/quit).
func (s *server) loop() {
	var lastReconcile, lastPoll int64
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-s.quit:
			return
		case <-tick.C:
		}
		now := nowMS()
		s.flushPending()
		if now-lastReconcile < 3000 {
			continue
		}
		lastReconcile = now
		snap, err := s.snapshot()
		if err != nil {
			continue
		}
		s.reconcile(snap)
		s.observeDisplays(snap)
		if now-lastPoll >= state.ActivityPollMS {
			lastPoll = now
			sampledAt := s.pollActivity(snap)
			s.autoReap(sampledAt)
		}
		s.retryEvacuations()
		s.updateKeepDisplay()
	}
}

// requestQuit makes loop return.
func (s *server) requestQuit() {
	_ = s.lifecycle.beginQuit(true, nil)
	s.quitMu.Do(func() { close(s.quit) })
}

// shutdown closes proxies and connections before quitting (in pipe mode Chrome then closes normally).
func (s *server) shutdown() {
	s.flushPending()
	s.mu.Lock()
	lives := make([]*liveInst, 0, len(s.live))
	for _, l := range s.live {
		lives = append(lives, l)
	}
	s.mu.Unlock()
	for _, l := range lives {
		if l.link != nil {
			l.link.Close()
		}
	}
	_ = syswatch.KeepDisplayOn(false)
	s.logf("serve quit")
}

// reconcile checks the instances: registered ones are synced to window tracking; orphans (see isOrphan: left from before a serve restart, adopted without a
// CDP connection, or a failed start whose exit was not confirmed) are closed normally. Closing checks the PID and creation time from the snapshot used
// for the decision (ReapPick): the snapshot is slightly older than the live records, so an instance that just exited normally is also taken for an
// orphan, and closing by port would close the new instance that has just been given the port.
func (s *server) reconcile(snap *winmgr.Snapshot) {
	st := s.store.Copy()
	for _, pid := range snap.InstancePIDs() {
		info, _ := snap.InstanceOf(pid)
		if !s.isOrphan(info.Port, pid, info.Pipe) {
			continue
		}
		created, err := winmgr.ProcessCreated(pid)
		if err != nil {
			continue // the process has exited
		}
		s.mu.Lock()
		busy := s.closing[info.Port]
		s.closing[info.Port] = true
		s.mu.Unlock()
		if busy {
			continue
		}
		s.logf("port %d (PID %d) is an orphan instance (pipe mode, no managed connection, not starting), closing it", info.Port, pid)
		go func(pick state.ReapPick) {
			if _, err := s.closeExpectedInstance(pick.Port, 5*time.Second, "orphan instance", &pick); err != nil {
				s.logf("port %d (PID %d): closing the orphan instance did not finish: %v", pick.Port, pick.PID, err)
			}
			s.mu.Lock()
			delete(s.closing, pick.Port)
			s.mu.Unlock()
		}(state.ReapPick{Port: info.Port, PID: pid, Created: created})
	}
	for _, in := range st.Sorted() {
		s.mu.Lock()
		l := s.live[in.Port]
		s.mu.Unlock()
		if l == nil || l.pid != in.PID {
			continue
		}
		h, _ := strconv.ParseUint(trim0x(in.HWND), 16, 64)
		s.tracker.Set(in.Port, winmgr.Tracked{PID: in.PID, HWND: uintptr(h), Slot: in.Slot, Placed: in.Placed, Hold: in.Hold, Peek: in.Peek})
	}
}

// isOrphan reports whether the instance process pid on this port is an orphan: pipe mode, no managed connection and a port that is not starting (until the
// start returns, it cleans up its own process). No managed connection means that this serve has no live record of it (left from before a serve restart,
// or unregistered after a failed start without a confirmed exit) or that it was adopted by place without a CDP connection.
// Nobody holds the CDP pipe of an orphan any more, so no user can control it again.
func (s *server) isOrphan(port int, pid uint32, pipe bool) bool {
	if !pipe {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.live[port]
	return (l == nil || l.pid != pid || l.link == nil) && !s.starting[port]
}

func trim0x(h string) string {
	if len(h) > 2 && h[:2] == "0x" {
		return h[2:]
	}
	return h
}

// adoptExisting takes over existing instances when serve starts (see reconcile).
func (s *server) adoptExisting() {
	if snap, err := s.snapshot(); err == nil {
		s.reconcile(snap)
	}
}

// addLive registers the runtime and starts a goroutine that waits for the process to exit.
func (s *server) addLive(l *liveInst) {
	s.mu.Lock()
	s.live[l.port] = l
	s.mu.Unlock()
	go func() {
		for {
			if exited, _ := l.proc.Wait(-1); exited {
				s.exited(l)
				return
			}
			s.logf("port %d: failed to wait for the instance to exit, retrying", l.port)
			time.Sleep(time.Second)
		}
	}()
	if l.link != nil {
		go func() {
			// After Chrome closes the pipe (the browser window was closed), it exits only once our end is closed too
			<-l.link.Done()
			s.logf("port %d: CDP upstream disconnected, closing the connection", l.port)
			l.link.Close()
		}()
	}
}

// finishStopLease is called by the closing side after the process exit is confirmed: it writes the receipt with the real mode (normal / forced) to the lease
// table (keeping an existing one) and closes the lease. With the stopping mark set, the exited goroutine does not write already-exited first, so this
// is the only place that writes when the closing side has taken over.
func (s *server) finishStopLease(l *liveInst, mode string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l.leaseID != "" {
		s.leases.Finish(l.leaseID, mode)
	}
}

// leaseExit handles the lease part of an exit: unless the closing side has taken over (stopping), it writes an already-exited receipt, which closes the lease;
// it also removes the live record. When the closing side has taken over, the actual mode (normal / forced) is known only after its confirmation and is
// written by finishStopLease. Receipt and removal happen in one s.mu section: registering a lease checks under the same lock that live[port] is still this
// instance, so the two cannot interleave.
func (s *server) leaseExit(l *liveInst) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l.leaseID != "" && !l.stopping {
		s.leases.Finish(l.leaseID, "already-exited")
	}
	if cur := s.live[l.port]; cur == l {
		delete(s.live, l.port)
	}
}

// exited handles the exit of an instance process: notify unless stop / reap caused it, clear the registration, close the proxy (clients are disconnected at once) and free the slot.
func (s *server) exited(l *liveInst) {
	s.leaseExit(l)
	if l.link != nil {
		l.link.Close()
	}
	l.proc.Close()
	s.tracker.RemoveIf(l.port, l.pid) // a new instance may have reused the port, remove only our own entry
	s.flushPending()
	s.mu.Lock()
	expected := l.expected
	s.mu.Unlock()
	var in *state.Inst
	s.store.View(func(st *state.State) {
		if x := st.Get(l.port); x != nil && x.PID == l.pid {
			cp := *x
			in = &cp
		}
	})
	s.logf("port %d: process exited (%s)", l.port, map[bool]string{true: "expected", false: "unexpected"}[expected])
	if !expected {
		if in == nil {
			in = &state.Inst{Port: l.port}
		}
		s.notify(state.NoticeCrashed(in))
	}
	s.updateKeepDisplay()
}

// onForeground: an instance window became the foreground window. Only an event is recorded when the user clicked it (the mouse hook saw a non-injected click on
// the window within 1 second), used its taskbar button or thumbnail (a non-injected click on the Explorer taskbar within 1 second) or switched to it with
// Alt+Tab / Task View. For an activation by a program, first check that the window really is in the foreground now: if so, record the event and notify (once
// per instance in 10 minutes); if not (a flicker that ended before the event arrived, or a false report caused by a window.open popup window), record only
// focus:transient without notifying. The log carries src (the previous foreground window and the time since the last keyboard or mouse input) to trace the cause.
func (s *server) onForeground(port int, hwnd uintptr, src winmgr.FgSource) {
	fg := winmgr.Foreground
	if s.fgFunc != nil {
		fg = s.fgFunc
	}
	cur := fg()
	switch winmgr.JudgeForeground(hwnd, cur, src) {
	case winmgr.ForegroundUserClick:
		s.logf("port %d: instance window 0x%X activated by a user click", port, hwnd)
		s.addPending(port, state.Event{T: nowMS(), Kind: "focus:user-click"})
		return
	case winmgr.ForegroundUserTaskbar:
		s.logf("port %d: instance window 0x%X brought to the foreground by the user through its taskbar button (%s), recorded without notifying", port, hwnd, src)
		s.addPending(port, state.Event{T: nowMS(), Kind: "focus:user-taskbar"})
		return
	case winmgr.ForegroundUserShell:
		s.logf("port %d: instance window 0x%X brought to the foreground by the user through Alt+Tab / Task View (%s), recorded without notifying", port, hwnd, src)
		s.addPending(port, state.Event{T: nowMS(), Kind: "focus:user-shell"})
		return
	case winmgr.ForegroundReturned:
		s.logf("port %d: instance window 0x%X is the foreground again after a dialog or menu of wingrid, recorded without notifying", port, hwnd)
		s.addPending(port, state.Event{T: nowMS(), Kind: "focus:returned"})
		return
	case winmgr.ForegroundTransient:
		s.logf("port %d: foreground event of instance window 0x%X (not a user click) arrived when the foreground was already 0x%X, recorded as transient without notifying (%s)", port, hwnd, cur, src)
		s.addPending(port, state.Event{T: nowMS(), Kind: "focus:transient"})
		return
	}
	s.logf("port %d: instance window 0x%X became the foreground window (not a user click; %s)", port, hwnd, src)
	s.addPending(port, state.Event{T: nowMS(), Kind: "focus:foreground"})
	s.mu.Lock()
	last := s.fgNoted[port]
	notify := nowMS()-last >= 10*60_000
	if notify {
		s.fgNoted[port] = nowMS()
	}
	s.mu.Unlock()
	if notify {
		var in *state.Inst
		s.store.View(func(st *state.State) {
			if x := st.Get(port); x != nil {
				cp := *x
				in = &cp
			}
		})
		if in == nil {
			in = &state.Inst{Port: port}
		}
		s.notify(state.NoticeForeground(in))
	}
}

// updateKeepDisplay: while serve runs it always asks for the screen to stay on and the system not to sleep, whether or not there are instances or tasks.
// An idle screen turns off and then locks the session; while locked or off, recordings lose the monitor's vertical sync and their timing is invalid.
// When serve quits, the thread holding this state ends with the process and the request is dropped automatically.
// Success is remembered only once the request worked; after a failure the next call (every 3 seconds in loop) retries, and the same error is logged once.
func (s *server) updateKeepDisplay() {
	s.mu.Lock()
	on := s.keepOn
	s.mu.Unlock()
	if on {
		return
	}
	if err := syswatch.KeepDisplayOn(true); err != nil {
		s.mu.Lock()
		first := s.keepErr != err.Error()
		s.keepErr = err.Error()
		s.mu.Unlock()
		if first {
			s.logf("keep-awake request failed (will retry): %v", err)
		}
		return
	}
	s.mu.Lock()
	s.keepOn, s.keepErr = true, ""
	s.mu.Unlock()
	s.logf("keep-awake: true (the screen stays on while serve runs)")
}

// session returns the live session state (session locked, screen off); nil (unknown) if the system event watcher did not start.
func (s *server) session() *api.Session {
	if s.sys == nil {
		return nil
	}
	st := s.sys.Get()
	return &api.Session{Locked: st.Locked, ScreenOff: st.ScreenOff}
}

// watchSystem handles system events: a locked session or a screen that is off is recorded in the events of all instances (recordings become invalid), and holders
// of the recording lock are also notified. Monitor changes do not come as system events; loop finds them by polling (observeDisplays).
func (s *server) watchSystem(ctx context.Context, evs <-chan syswatch.Event) {
	for {
		select {
		case <-ctx.Done():
			return
		case e, ok := <-evs:
			if !ok {
				return
			}
			s.onSystemEvent(e)
		}
	}
}

func (s *server) onSystemEvent(e syswatch.Event) {
	s.logf("system event: %s %s", e.Kind, e.Detail)
	switch e.Kind {
	case "lock", "display-off":
		kind := map[string]string{"lock": "lock", "display-off": "screen-off"}[e.Kind]
		var holders []state.Holder
		var ports []int
		s.store.View(func(st *state.State) {
			if ls := st.Locks["rec"]; ls != nil {
				holders = ls.Holders
			}
			for _, in := range st.Sorted() {
				ports = append(ports, in.Port)
			}
		})
		// A locked session or a screen that is off affects all instances; the second side of a paired recording must keep this evidence too.
		for _, port := range ports {
			s.addPending(port, state.Event{T: nowMS(), Kind: kind})
		}
		s.flushPending()
		for _, holder := range holders {
			s.notify(state.Notice{Title: map[string]string{"lock": i18n.T("Session locked during a recording", "录帧期间锁屏"), "screen-off": i18n.T("Screen off during a recording", "录帧期间关屏")}[kind],
				Text: fmt.Sprintf(i18n.T("%[2]s while port %[1]d held the recording lock. This recording is invalid (moved is true in events), please record it again.", "端口 %d 持有录帧锁时发生%s，这段录帧应作废（events 的 moved 为 true），请重录。"), holder.Port, map[string]string{"lock": i18n.T("The session was locked", "锁屏"), "screen-off": i18n.T("The screen turned off", "关屏")}[kind])})
		}
	}
}

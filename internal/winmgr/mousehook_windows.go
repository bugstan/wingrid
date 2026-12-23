package winmgr

// Low-level mouse hook: on its own locked thread it records position, time and injected flag of recent mouse button
// presses and releases (ring buffer, the last clickRing). They are used to decide on a foreground event whether the
// user just clicked an instance window or a taskbar button (see JudgeForeground; picked by the time the event
// happened) and, after placing an instance window, whether the user picked the foreground (see UserPicked; a WinEvent
// hook on the same thread records the times of recent foreground changes). Only button actions have their position
// recorded; for moves just the time of the last mouse action is stored atomically (to tell mouse from keyboard as the
// last input, see ShellSwitch). The callback only copies data and posts a message to its own thread; the window under
// the cursor is resolved after the callback returns so that system mouse input is not slowed down (a low-level hook
// callback that times out is skipped by the system and makes the mouse stutter everywhere, which is why this thread
// does nothing else).

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/bugstan/wingrid/internal/i18n"
)

var (
	pSetWindowsHookExW  = user32.NewProc("SetWindowsHookExW")
	pUnhookWindowsHook  = user32.NewProc("UnhookWindowsHookEx")
	pCallNextHookEx     = user32.NewProc("CallNextHookEx")
	pGetMessageW        = user32.NewProc("GetMessageW")
	pPostThreadMessageW = user32.NewProc("PostThreadMessageW")
)

const (
	whMouseLL     = 14
	wmQuit        = 0x0012
	wmApp         = 0x8000
	llmhfInjected = 0x01 // LLMHF_INJECTED
	llmhfLowerIL  = 0x02 // LLMHF_LOWER_IL_INJECTED
	wmLButtonDown = 0x0201
	wmLButtonUp   = 0x0202
	wmRButtonDown = 0x0204
	wmRButtonUp   = 0x0205
	wmMButtonDown = 0x0207
	wmMButtonUp   = 0x0208
	wmXButtonDown = 0x020B
	wmXButtonUp   = 0x020C
	gaRoot        = 2
)

// msllHook is MSLLHOOKSTRUCT.
type msllHook struct {
	X, Y      int32
	MouseData uint32
	Flags     uint32
	Time      uint32
	Extra     uintptr
}

var mouse struct {
	mu     sync.Mutex
	buf    [clickRing]clickRec // ring buffer: the nth action is written to buf[n%clickRing]
	n      uint64              // total number of actions recorded
	thread uintptr             // hook thread ID; 0 if not running
	fg     fgHistory           // recent foreground changes (recorded by the WinEvent hook on the same thread, also while the Tracker thread is busy placing windows)
}

// fgEventCB records a foreground change (delivered out-of-context on the hook thread; only copies data).
var fgEventCB = syscall.NewCallback(func(_ uintptr, _ uint32, hwnd uintptr, idObject, idChild int32, _ uint32, at uint32) uintptr {
	if idObject == 0 && idChild == 0 {
		mouse.mu.Lock()
		mouse.fg.add(fgRec{hwnd: hwnd, tick: at})
		mouse.mu.Unlock()
	}
	return 0
})

// foregroundRecs returns the recorded recent foreground changes in order; ok false means there are no records to use
// (the hook is not running).
func foregroundRecs() ([]fgRec, bool) {
	mouse.mu.Lock()
	defer mouse.mu.Unlock()
	if mouse.thread == 0 {
		return nil, false
	}
	return mouse.fg.recs(), true
}

// foregroundAgo returns how many milliseconds ago hwnd last became the foreground since from; -1 without a record (or
// when the hook is not running).
func foregroundAgo(hwnd uintptr, from uint32) int64 {
	recs, ok := foregroundRecs()
	if !ok {
		return -1
	}
	t, ok := lastForegroundSince(recs, hwnd, from)
	if !ok {
		return -1
	}
	return max(tickAfter(tickNow(), t), 0)
}

// recentClicks returns the buffered actions in order; empty when the hook is not running.
func recentClicks() []clickRec {
	mouse.mu.Lock()
	defer mouse.mu.Unlock()
	if mouse.thread == 0 {
		return nil
	}
	k := min(mouse.n, clickRing)
	out := make([]clickRec, 0, k)
	for i := mouse.n - k; i < mouse.n; i++ {
		out = append(out, mouse.buf[i%clickRing])
	}
	return out
}

// mouseAny is the time of the last mouse action (including moves, the wheel and injected ones); bit 32 set means one
// was recorded. Only an atomic store, so mouse moves are not slowed down.
var mouseAny atomic.Uint64

// lastMouseTick returns the time of the last mouse action; ok is false when the hook is not running or there was no
// action yet.
func lastMouseTick() (uint32, bool) {
	mouse.mu.Lock()
	running := mouse.thread != 0
	mouse.mu.Unlock()
	v := mouseAny.Load()
	return uint32(v), running && v>>32 != 0
}

var mouseHookCB = syscall.NewCallback(func(code int32, wp, lp uintptr) uintptr {
	if code >= 0 && lp != 0 {
		mouseAny.Store(1<<32 | uint64((*(**msllHook)(unsafe.Pointer(&lp))).Time))
		var isDown, isUp bool
		switch wp {
		case wmLButtonDown, wmRButtonDown, wmMButtonDown, wmXButtonDown:
			isDown = true
		case wmLButtonUp, wmRButtonUp, wmMButtonUp, wmXButtonUp:
			isUp = true
		}
		if isDown || isUp {
			h := *(**msllHook)(unsafe.Pointer(&lp)) // lp points to the system's MSLLHOOKSTRUCT (valid during the callback)
			c := clickRec{x: h.X, y: h.Y, tick: h.Time, down: isDown, injected: h.Flags&(llmhfInjected|llmhfLowerIL) != 0}
			mouse.mu.Lock()
			mouse.buf[mouse.n%clickRing] = c
			mouse.n++
			th := mouse.thread
			mouse.mu.Unlock()
			pPostThreadMessageW.Call(th, wmApp, 0, 0)
		}
	}
	r, _, _ := pCallNextHookEx.Call(0, uintptr(code), wp, lp)
	return r
})

// resolveClick gets the top-level window, class name and process at the click position (called on the hook thread,
// outside the callback).
func resolveClick(c *clickRec) {
	if c.resolved {
		return
	}
	w, _, _ := pWindowFromPoint.Call(uintptr(uint32(c.x)) | uintptr(uint32(c.y))<<32)
	root, _, _ := pGetAncestor.Call(w, gaRoot)
	if root == 0 {
		root = w
	}
	var pid uint32
	pGetWindowThreadProcessId.Call(root, uintptr(unsafe.Pointer(&pid)))
	c.root, c.class, c.pid, c.resolved = root, className(root), pid, true
}

// startMouseHook installs the low-level mouse hook and the WinEvent hook that records foreground changes on a new
// locked thread; it returns an error if either cannot be installed (the Tracker then fails to start). stop removes
// the hooks and ends the thread.
func startMouseHook() (stop func(), err error) {
	errc := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer close(done)
		tid, _, _ := pGetCurrentThreadId.Call()
		h, _, e := pSetWindowsHookExW.Call(whMouseLL, mouseHookCB, 0, 0)
		if h == 0 {
			errc <- fmt.Errorf(i18n.T("low-level mouse hook: %w", "低级鼠标钩子：%w"), e)
			return
		}
		defer pUnhookWindowsHook.Call(h)
		// Record the times of foreground changes on the same thread (RestoreTarget and UserPicked check against them)
		fh, _, e := pSetWinEventHook.Call(eventSystemForeground, eventSystemForeground, 0, fgEventCB, 0, 0, wineventOutOfContext)
		if fh == 0 {
			errc <- fmt.Errorf(i18n.T("foreground change hook: %w", "前台变化钩子：%w"), e)
			return
		}
		defer pUnhookWinEvent.Call(fh)
		mouse.mu.Lock()
		mouse.thread = tid
		mouse.mu.Unlock()
		errc <- nil
		var msg [48]byte
		for {
			r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&msg[0])), 0, 0, 0)
			if int32(r) <= 0 { // WM_QUIT or an error
				break
			}
			if *(*uint32)(unsafe.Pointer(&msg[8])) == wmApp { // MSG.message (after hwnd)
				resolvePending()
			}
		}
		mouse.mu.Lock()
		mouse.thread = 0
		mouse.mu.Unlock()
	}()
	if err := <-errc; err != nil {
		<-done
		return nil, err
	}
	return func() {
		mouse.mu.Lock()
		th := mouse.thread
		mouse.mu.Unlock()
		if th != 0 {
			pPostThreadMessageW.Call(th, wmQuit, 0, 0)
		}
		<-done
	}, nil
}

// resolvePending resolves the buffered actions whose window is not resolved yet (called on the hook thread; new
// actions may arrive meanwhile, so only the same action is filled in).
func resolvePending() {
	mouse.mu.Lock()
	var todo []uint64
	for i := mouse.n - min(mouse.n, clickRing); i < mouse.n; i++ {
		if !mouse.buf[i%clickRing].resolved {
			todo = append(todo, i)
		}
	}
	mouse.mu.Unlock()
	for _, i := range todo {
		mouse.mu.Lock()
		if mouse.n-i > clickRing { // already overwritten by a new action
			mouse.mu.Unlock()
			continue
		}
		c := mouse.buf[i%clickRing]
		mouse.mu.Unlock()
		resolveClick(&c)
		mouse.mu.Lock()
		if mouse.n-i <= clickRing {
			mouse.buf[i%clickRing] = c
		}
		mouse.mu.Unlock()
	}
}

// mouseClick converts an action to a MouseClick (ago is milliseconds before the reference time); an unresolved
// position is resolved on the spot.
func mouseClick(c clickRec, ago int64) MouseClick {
	resolveClick(&c)
	return MouseClick{AgoMS: ago, Down: c.down, Root: c.root, Class: c.class, Exe: processExe(c.pid), Injected: c.injected}
}

// lastClicksAt returns the last mouse button press and release before the time at (GetTickCount, such as when a
// foreground event happened), with AgoMS in milliseconds before at; AgoMS is -1 without a record (or when the hook is
// not running). Counting from the event time instead of the processing time keeps a user click from looking too old
// when the Tracker thread is busy and the event arrives late.
func lastClicksAt(at uint32) (down, up MouseClick) {
	recs := recentClicks()
	conv := func(isDown bool) MouseClick {
		c, ago, ok := latestBefore(recs, isDown, at)
		if !ok {
			return MouseClick{AgoMS: -1}
		}
		return mouseClick(c, ago)
	}
	return conv(true), conv(false)
}

// clicksSinceTick returns the mouse button actions since from (AgoMS is milliseconds before now); empty when the hook
// is not running.
func clicksSinceTick(from uint32) []MouseClick {
	now := tickNow()
	var out []MouseClick
	for _, c := range clicksSince(recentClicks(), from) {
		out = append(out, mouseClick(c, max(tickAfter(now, c.tick), 0)))
	}
	return out
}

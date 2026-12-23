package winmgr

// Picks mouse button actions recorded by the low-level mouse hook by time (pure logic; the hook itself is in
// mousehook_windows.go):
//   - A foreground event looks for the latest press / release before the moment the event happened (dwmsEventTime of
//     the WinEvent), not before the moment it is processed: while the Tracker thread is busy (auto-restore placing a
//     window, re-registering a taskbar button) events arrive late, and by processing time a user click would look
//     more than 1 second old.
//   - User clicks while an instance window is being placed or started (since the foreground was marked), together
//     with the times of foreground changes, tell "a program took the foreground" from "the user clicked this window"
//     (UserPicked).

// clickRing is the number of recent mouse button actions kept (a press and a release count as one each).
const clickRing = 32

// clickRec is a mouse button action copied by the hook; root / class / pid are valid once resolved is set.
type clickRec struct {
	x, y     int32
	tick     uint32 // message time (GetTickCount, wraps after about 49.7 days)
	down     bool   // true for a press, false for a release
	injected bool
	resolved bool
	root     uintptr
	class    string
	pid      uint32
}

// tickAfter returns by how many milliseconds a is later than b (signed difference, so GetTickCount wraparound works;
// negative when a is earlier).
func tickAfter(a, b uint32) int64 { return int64(int32(a - b)) }

// latestBefore finds in recs (in order of occurrence) the last press (down true) or release not later than at, and
// returns it with its distance to at in milliseconds.
func latestBefore(recs []clickRec, down bool, at uint32) (clickRec, int64, bool) {
	for i := len(recs) - 1; i >= 0; i-- {
		c := recs[i]
		if c.down != down {
			continue
		}
		if ago := tickAfter(at, c.tick); ago >= 0 {
			return c, ago, true
		}
	}
	return clickRec{}, 0, false
}

// clicksSince returns the actions in recs not earlier than from (order kept).
func clicksSince(recs []clickRec, from uint32) []clickRec {
	var out []clickRec
	for _, c := range recs {
		if tickAfter(c.tick, from) >= 0 {
			out = append(out, c)
		}
	}
	return out
}

// fgRec is a foreground change (EVENT_SYSTEM_FOREGROUND): the window that became the foreground and the event time
// (GetTickCount).
type fgRec struct {
	hwnd uintptr
	tick uint32
}

// fgRing is the number of recent foreground changes kept. It must cover every foreground change during one placement
// / start (seconds to tens of seconds); otherwise the window the user switched to after mark is pushed out, and
// RestoreTarget falls back to the old window in mark and pulls the user back. Several instances starting in a row and
// flashing to the foreground, or Alt+Tab passing through the switcher, each produce several entries.
const fgRing = 256

// fgHistory is a ring buffer of the last fgRing foreground changes: the nth is written to buf[n%fgRing].
type fgHistory struct {
	buf [fgRing]fgRec
	n   uint64 // total number of changes recorded
}

// add records a foreground change.
func (h *fgHistory) add(r fgRec) {
	h.buf[h.n%fgRing] = r
	h.n++
}

// recs returns the buffered changes in order.
func (h *fgHistory) recs() []fgRec {
	k := min(h.n, fgRing)
	out := make([]fgRec, 0, k)
	for i := h.n - k; i < h.n; i++ {
		out = append(out, h.buf[i%fgRing])
	}
	return out
}

// lastForegroundSince finds in recs (in order of occurrence) when hwnd last became the foreground since from.
func lastForegroundSince(recs []fgRec, hwnd uintptr, from uint32) (uint32, bool) {
	for i := len(recs) - 1; i >= 0; i-- {
		if r := recs[i]; r.hwnd == hwnd && tickAfter(r.tick, from) >= 0 {
			return r.tick, true
		}
	}
	return 0, false
}

// RestoreTarget picks the window that gets the foreground back after an instance window was placed / started: the
// last foreground window that is not an instance window (ours), after mark and before the current foreground cur (the
// instance window that took it) last became the foreground, i.e. the window the user was in just before the instance
// Chrome took over. When the user switched to another program B during the placement and only then lost the
// foreground, it goes back to B instead of pulling the user to mark.HWND, the window from before the placement. It
// falls back to mark.HWND when there was no other foreground change, when there is no record of cur becoming the
// foreground, or when foreground changes are not recorded (ok false: the hook is not installed). recs is in order of
// occurrence.
func RestoreTarget(recs []fgRec, ok bool, mark FgMark, cur uintptr, ours func(uintptr) bool) uintptr {
	if !ok {
		return mark.HWND
	}
	end := -1
	for i := len(recs) - 1; i >= 0; i-- {
		if r := recs[i]; r.hwnd == cur && tickAfter(r.tick, mark.Tick) >= 0 {
			end = i
			break
		}
	}
	for i := end - 1; i >= 0; i-- {
		r := recs[i]
		if tickAfter(r.tick, mark.Tick) < 0 {
			break
		}
		if r.hwnd != 0 && r.hwnd != cur && !ours(r.hwnd) {
			return r.hwnd
		}
	}
	return mark.HWND
}

// UserPicked reports whether the current foreground cur was picked by the user's own click while an instance window
// was being placed / started (clicks are the mouse button actions of that period in order, AgoMS is milliseconds
// before now). Only the last non-injected press and the last non-injected release count (looked at separately: after
// a click on a taskbar thumbnail the thumbnail hides and the release may land elsewhere); either one is enough if it:
//   - landed on cur (the user clicked the instance window being moved): after cur became the foreground, or at most
//     UserClickMS before that;
//   - landed on the taskbar / a thumbnail (the user clicked its taskbar button): within UserClickMS of cur becoming
//     the foreground.
//
// fgAgoMS is how many milliseconds ago cur last became the foreground, -1 if unknown (foreground changes not
// recorded). In that case a click on cur still counts, but one on the taskbar cannot be checked and does not: the
// Start button, the notification area and other programs' buttons are on the taskbar too and must not pass for a
// click on this instance window. If the user then clicked elsewhere (the last click is not on cur / the taskbar), or
// the click and the foreground change are too far apart, it does not count and the foreground is given back as usual.
func UserPicked(cur uintptr, clicks []MouseClick, fgAgoMS int64) bool {
	var last [2]*MouseClick // last non-injected release, last non-injected press
	for i := range clicks {
		if c := &clicks[i]; !c.Injected {
			if c.Down {
				last[1] = c
			} else {
				last[0] = c
			}
		}
	}
	for _, c := range last {
		if c == nil {
			continue
		}
		switch {
		case cur != 0 && c.Root == cur:
			if fgAgoMS < 0 || c.AgoMS <= fgAgoMS+UserClickMS {
				return true
			}
		case isTaskbarClick(*c):
			if d := c.AgoMS - fgAgoMS; fgAgoMS >= 0 && d >= -UserClickMS && d <= UserClickMS {
				return true
			}
		}
	}
	return false
}

// inputMatchMS is the tolerance for treating the last input of GetLastInputInfo as a given mouse action (GetTickCount
// has a resolution of about 16 ms).
const inputMatchMS = 16

// inputBefore returns how many milliseconds before the event time at the last input happened; -1 if the input came
// after the event (the input before the event has been overwritten and cannot be known).
func inputBefore(at, input uint32) int64 {
	if d := tickAfter(at, input); d >= 0 {
		return d
	}
	return -1
}

// inputIsMouse reports whether the last input (time input) is the last mouse action recorded by the mouse hook (time
// mouse; ok means the hook has recorded one).
func inputIsMouse(input, mouse uint32, ok bool) bool {
	d := tickAfter(input, mouse)
	return ok && d >= -inputMatchMS && d <= inputMatchMS
}

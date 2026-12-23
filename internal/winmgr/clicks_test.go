package winmgr

import "testing"

// Clicks are picked by the time the foreground event happened: when the Tracker thread is busy (auto-restore can
// block it for seconds) the event arrives late, yet the user click is still within UserClickMS.
func TestLatestBeforeUsesEventTime(t *testing.T) {
	recs := []clickRec{
		{tick: 1000, down: true, root: 9},
		{tick: 1080, down: false, root: 9},
		{tick: 5000, down: true, root: 1}, // the user clicked instance window B during a restore: the press activates it
		{tick: 5060, down: false, root: 1},
		{tick: 7000, down: true, root: 3}, // another click elsewhere before the event is processed
	}
	at := uint32(5010) // when B's foreground event happened; it is already 8000 when processed
	c, ago, ok := latestBefore(recs, true, at)
	if !ok || c.root != 1 || ago != 10 {
		t.Fatalf("press: %+v ago=%d ok=%v, want the press on B, 10 ms", c, ago, ok)
	}
	c, ago, ok = latestBefore(recs, false, at)
	if !ok || c.root != 9 || ago != 3930 {
		t.Fatalf("release: %+v ago=%d ok=%v, want the earlier release", c, ago, ok)
	}
	src := FgSource{Down: MouseClick{AgoMS: 10, Root: 1}, Up: MouseClick{AgoMS: 3930, Root: 9}}
	if JudgeForeground(1, 1, src) != ForegroundUserClick {
		t.Fatal("by event time the click on B is within 1 second and should count as a user click")
	}
	if _, _, ok := latestBefore(recs, true, 999); ok {
		t.Fatal("no press before the event: should find nothing")
	}
	if _, _, ok := latestBefore(nil, true, 1); ok {
		t.Fatal("no records: should find nothing")
	}
	// GetTickCount wraparound: the event is after the wrap, the click before it
	wrap := []clickRec{{tick: 0xFFFFFF00, down: true, root: 1}}
	if _, ago, ok := latestBefore(wrap, true, 0x10); !ok || ago != 0x110 {
		t.Fatalf("wraparound: ago=%d ok=%v", ago, ok)
	}
}

func TestClicksSince(t *testing.T) {
	recs := []clickRec{{tick: 100}, {tick: 200}, {tick: 300}}
	if got := clicksSince(recs, 200); len(got) != 2 || got[0].tick != 200 || got[1].tick != 300 {
		t.Fatalf("got %+v", got)
	}
	if got := clicksSince(recs, 301); len(got) != 0 {
		t.Fatalf("no action after that time, got %+v", got)
	}
	if got := clicksSince([]clickRec{{tick: 5}}, 0xFFFFFFF0); len(got) != 1 {
		t.Fatal("an action after the wraparound should count as after the start")
	}
}

// The user clicked the instance window being moved (or its taskbar button) during a placement: the foreground is not
// given back to the window from before. Only the last non-injected press / release counts, and a taskbar click must
// also be within 1 second of cur becoming the foreground; injected clicks, clicks elsewhere, a later click elsewhere,
// and a click too far from the foreground change do not count.
func TestUserPicked(t *testing.T) {
	const cur = 0x42
	click := func(root uintptr, class, exe string, down bool, ago int64) MouseClick {
		return MouseClick{AgoMS: ago, Down: down, Root: root, Class: class, Exe: exe}
	}
	pair := func(root uintptr, class, exe string, ago int64) []MouseClick { // released 60 ms after the press
		return []MouseClick{click(root, class, exe, true, ago+60), click(root, class, exe, false, ago)}
	}
	taskbar := func(ago int64) []MouseClick { return pair(7, "Shell_TrayWnd", "explorer.exe", ago) }
	chrome := func(ago int64) []MouseClick { return pair(cur, "Chrome_WidgetWin_1", "chrome.exe", ago) }
	code := func(ago int64) []MouseClick { return pair(5, "Chrome_WidgetWin_1", "Code.exe", ago) }
	cat := func(parts ...[]MouseClick) []MouseClick {
		var out []MouseClick
		for _, p := range parts {
			out = append(out, p...)
		}
		return out
	}
	cases := []struct {
		name   string
		clicks []MouseClick
		fgAgo  int64
		want   bool
	}{
		{"no click", nil, 100, false},
		{"clicked this instance window, which then became the foreground", chrome(990), 1000, true},
		{"clicked this instance window, foreground change not recorded", chrome(990), -1, true},
		{"user clicked inside the instance window after it took the foreground", chrome(200), 3000, true},
		{"clicked the instance window, then back in VS Code, later the instance window took the foreground", cat(chrome(8000), code(6000)), 2000, false},
		{"clicked the instance window, switched away by keyboard, much later it took the foreground", chrome(9000), 2000, false},
		{"clicked its taskbar button (the release activates)", taskbar(1000), 990, true},
		{"thumbnail: press on the taskbar, release elsewhere", []MouseClick{click(7, "XamlExplorerHostIslandWindow", "explorer.exe", true, 1100), click(5, "Chrome_WidgetWin_1", "Code.exe", false, 1050)}, 1040, true},
		{"clicked the Start button / another program's taskbar button while waiting for the start, taken seconds later", taskbar(8000), 3000, false},
		{"taskbar click, but foreground change not recorded", taskbar(1000), -1, false},
		{"clicked the taskbar, then VS Code", cat(taskbar(1500), code(1200)), 1000, false},
		{"injected click", []MouseClick{{AgoMS: 10, Down: true, Root: cur, Injected: true}}, 0, false},
		{"click on another window", code(10), 0, false},
	}
	for _, c := range cases {
		if got := UserPicked(cur, c.clicks, c.fgAgo); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
	if UserPicked(0, []MouseClick{{Root: 0}}, -1) {
		t.Error("an empty foreground should not count as clicked")
	}
}

func TestLastForegroundSince(t *testing.T) {
	recs := []fgRec{{hwnd: 1, tick: 100}, {hwnd: 2, tick: 200}, {hwnd: 1, tick: 300}, {hwnd: 3, tick: 400}}
	if at, ok := lastForegroundSince(recs, 1, 50); !ok || at != 300 {
		t.Fatalf("want the latest time: %d %v", at, ok)
	}
	if _, ok := lastForegroundSince(recs, 1, 301); ok {
		t.Fatal("no change after the start: should find nothing")
	}
	if _, ok := lastForegroundSince(recs, 9, 0); ok {
		t.Fatal("a window that never was the foreground should not be found")
	}
	if at, ok := lastForegroundSince([]fgRec{{hwnd: 1, tick: 5}}, 1, 0xFFFFFFF0); !ok || at != 5 {
		t.Fatal("a change after the wraparound should count as after the start")
	}
}

// Last input of GetLastInputInfo: one after the event is not the input before the event (late processing must not
// record 0); one at the same time as the mouse hook's record is a mouse action.
func TestInputBeforeAndIsMouse(t *testing.T) {
	if got := inputBefore(5000, 4800); got != 200 {
		t.Fatalf("input 200 ms before the event: %d", got)
	}
	if got := inputBefore(5000, 5300); got != -1 {
		t.Fatalf("input after the event should give -1 (not 0): %d", got)
	}
	if got := inputBefore(0x10, 0xFFFFFF00); got != 0x110 {
		t.Fatalf("wraparound: %d", got)
	}
	if !inputIsMouse(1000, 1000, true) || !inputIsMouse(1000, 1000-inputMatchMS, true) {
		t.Fatal("input at the same time as the mouse action is the mouse")
	}
	if inputIsMouse(1000, 900, true) || inputIsMouse(1000, 1000, false) {
		t.Fatal("not the mouse when the mouse action is much earlier or the hook recorded none")
	}
}

func TestRestoreTarget(t *testing.T) {
	const a, b, c, inst, other = 0xA, 0xB, 0xC, 0x51, 0x52
	ours := func(h uintptr) bool { return h == inst || h == other }
	mark := FgMark{HWND: a, Tick: 1000}
	cases := []struct {
		name string
		recs []fgRec
		ok   bool
		want uintptr
	}{
		// mark holds A, the user switches to B, then the Chrome instance takes the foreground: give it back to B, do
		// not pull the user to A
		{"user switched to B, then it was taken", []fgRec{{a, 900}, {b, 1500}, {inst, 2500}}, true, b},
		{"several programs in between: take the last", []fgRec{{b, 1200}, {c, 1800}, {inst, 2500}}, true, c},
		{"instance window took it directly from A", []fgRec{{a, 900}, {inst, 2500}}, true, a},
		{"skip other instance windows and an empty foreground", []fgRec{{b, 1200}, {other, 1300}, {0, 1400}, {inst, 2500}}, true, b},
		{"foreground changes before mark do not count", []fgRec{{b, 900}, {inst, 2500}}, true, a},
		{"instance window became the foreground several times: use the latest", []fgRec{{inst, 1100}, {b, 1200}, {inst, 2500}}, true, b},
		{"no record of the instance window becoming the foreground", []fgRec{{b, 1200}}, true, a},
		{"foreground changes not recorded (hook not installed)", []fgRec{{b, 1200}, {inst, 2500}}, false, a},
		{"GetTickCount wraparound", []fgRec{{b, 0xFFFFFFF0}, {inst, 20}}, true, b},
	}
	for _, tc := range cases {
		m := mark
		if tc.name == "GetTickCount wraparound" {
			m.Tick = 0xFFFFFF00
		}
		if got := RestoreTarget(tc.recs, tc.ok, m, inst, ours); got != tc.want {
			t.Errorf("%s: gives back to 0x%X, want 0x%X", tc.name, got, tc.want)
		}
	}
}

// With many foreground changes during a placement (several instances starting in a row and flashing to the
// foreground, the user's Alt+Tab passing through the switcher) records must not be pushed out too early: after the
// user switched to B, instance windows flashed to the foreground 20 times, and it should still go back to B, not to A
// from before the placement.
func TestRestoreTargetManyChanges(t *testing.T) {
	const a, b, inst, other = 0xA, 0xB, 0x51, 0x52
	ours := func(h uintptr) bool { return h == inst || h == other }
	var h fgHistory
	h.add(fgRec{a, 900})
	h.add(fgRec{b, 1100})
	tick := uint32(1200)
	for i := range 20 {
		w := uintptr(other)
		if i%2 == 1 {
			w = inst
		}
		h.add(fgRec{w, tick})
		tick += 50
	}
	if got := RestoreTarget(h.recs(), true, FgMark{HWND: a, Tick: 1000}, inst, ours); got != b {
		t.Errorf("gives back to 0x%X, want 0x%X (the record of B was pushed out)", got, b)
	}
}

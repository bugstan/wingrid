package serve

import (
	"testing"

	"github.com/bugstan/wingrid/internal/state"
	"github.com/bugstan/wingrid/internal/winmgr"
)

func kinds(s *server, port int) []string {
	var out []string
	for _, e := range s.pending[port] {
		out = append(out, e.Kind)
	}
	return out
}

// If the window is no longer in the foreground when the event arrives, record focus:transient without a notification; if it still is, record focus:foreground and notify.
func TestOnForegroundVerifiesCurrent(t *testing.T) {
	// An activation by a program notifies and reads the registration through store, so the test has a store like the real serve
	s := &server{store: newStore(t, func(uint32, int64) bool { return true }), pending: map[int][]state.Event{}, fgNoted: map[int]int64{}, live: map[int]*liveInst{}}
	var none winmgr.FgSource
	s.fgFunc = func() uintptr { return 0x99 }
	s.onForeground(9533, 0x10, none)
	if k := kinds(s, 9533); len(k) != 1 || k[0] != "focus:transient" {
		t.Fatalf("should be transient: %v", k)
	}
	if s.fgNoted[9533] != 0 {
		t.Fatal("a transient event should not count for the notification throttle")
	}
	s.fgFunc = func() uintptr { return 0x10 }
	s.onForeground(9533, 0x10, winmgr.FgSource{Down: winmgr.MouseClick{AgoMS: 50, Down: true, Root: 0x10}, Up: winmgr.MouseClick{AgoMS: -1}})
	if k := kinds(s, 9533); k[len(k)-1] != "focus:user-click" {
		t.Fatalf("user click: %v", k)
	}
	if s.fgNoted[9533] != 0 {
		t.Fatal("a user click does not notify")
	}
	// The user switched with the taskbar button: record focus:user-taskbar without notifying
	noClick := winmgr.MouseClick{AgoMS: -1}
	bar := winmgr.MouseClick{AgoMS: 80, Root: 0x20, Class: "Shell_SecondaryTrayWnd", Exe: "explorer.exe"}
	s.onForeground(9533, 0x10, winmgr.FgSource{InputAgoMS: 80, Down: bar, Up: bar})
	if k := kinds(s, 9533); k[len(k)-1] != "focus:user-taskbar" {
		t.Fatalf("switch through the taskbar: %v", k)
	}
	// The user switched with Alt+Tab: record focus:user-shell without notifying
	s.onForeground(9533, 0x10, winmgr.FgSource{Prev: 0x20, PrevClass: "XamlExplorerHostIslandWindow", PrevExe: "explorer.exe", InputAgoMS: 80, Down: noClick, Up: noClick})
	if k := kinds(s, 9533); k[len(k)-1] != "focus:user-shell" {
		t.Fatalf("switch with Alt+Tab: %v", k)
	}
	if s.fgNoted[9533] != 0 {
		t.Fatal("a switch by the user does not notify")
	}
	// The click was injected by a program: still not a user click, record focus:foreground and notify
	inj := bar
	inj.Injected = true
	s.onForeground(9533, 0x10, winmgr.FgSource{InputAgoMS: 80, Down: inj, Up: inj})
	if k := kinds(s, 9533); k[len(k)-1] != "focus:foreground" || s.fgNoted[9533] == 0 {
		t.Fatalf("an injected click should count as an activation by a program: %v", k)
	}
}

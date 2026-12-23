package winmgr

import (
	"testing"

	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/instance"
)

// Popup windows are stacked with the main window in the same slot and are above it: place / placeAll / move must
// place the registered main window, not the first in Z order.
func TestSnapshotMainWindow(t *testing.T) {
	win := func(h uintptr, pid uint32) Window {
		return Window{HWND: h, PID: pid, WinInfo: WinInfo{Visible: true, Title: "t", Class: "Chrome_WidgetWin_1"}}
	}
	s := &Snapshot{Wins: []Window{win(0x20, 5), win(0x30, 6), win(0x10, 5)}}
	cases := []struct {
		registered string
		want       uintptr
	}{
		{"0x10", 0x10}, {"0X10", 0x10}, {"", 0x20}, {"0x99", 0x20}, {"0x30", 0x20},
	}
	// Skip DevTools when nothing is registered
	dev := win(0x40, 5)
	dev.Title = "DevTools - localhost:5181/"
	if w, ok := (&Snapshot{Wins: []Window{dev, win(0x10, 5)}}).MainWindow(5, ""); !ok || w.HWND != 0x10 {
		t.Errorf("DevTools above, nothing registered: 0x%X, want 0x10", w.HWND)
	}
	for _, c := range cases {
		if w, ok := s.MainWindow(5, c.registered); !ok || w.HWND != c.want {
			t.Errorf("registered %q: 0x%X (%v), want 0x%X", c.registered, w.HWND, ok, c.want)
		}
	}
	if _, ok := s.MainWindow(7, "0x10"); ok {
		t.Error("a process without windows should have no main window")
	}
}

// A normal popup window does not fit the slot and reaches into the neighboring one: it occupies only its own slot,
// the instance of the neighboring slot is still restored to it, and the slot status shows it free. The same whether
// registered or not and whether the main window still exists (after it closed only the popup window remains, decided
// by geometry); an instance with a single window that fits its slot goes by the 10% threshold as usual.
func TestPopupNotOccupying(t *testing.T) {
	slots := []geom.Slot{
		{No: 1, Rect: geom.Rect{X: 2560, W: 637, H: 1552}},
		{No: 2, Rect: geom.Rect{X: 3201, W: 637, H: 1552}},
	}
	nameA, _ := instance.UserDirName(instance.PortMin)
	nameB, _ := instance.UserDirName(instance.PortMin + 1)
	win := func(h uintptr, pid uint32, f geom.Rect) Window {
		return Window{HWND: h, PID: pid, WinInfo: WinInfo{Visible: true, Title: "t", Class: "Chrome_WidgetWin_1", Frame: f}}
	}
	popup := geom.Rect{X: 2560, W: 759, H: 1552}                      // 118 pixels into slot 2 (about 18.5%)
	away := win(0x30, 11, geom.Rect{X: 100, Y: 100, W: 637, H: 1552}) // B was dragged away by the user
	procs := map[uint32]*Proc{
		10: {Args: instance.Args{Main: true, Pipe: true, UserDir: nameA}},
		11: {Args: instance.Args{Main: true, Pipe: true, UserDir: nameB}},
	}
	check := func(name string, s *Snapshot, wantFree2 bool) {
		t.Helper()
		sl, err := s.PickSlot(0, 2, s.OwnWindows(11))
		if got := err == nil && sl.No == 2; got != wantFree2 {
			t.Errorf("%s: B restored to %v (%v), want back to slot 2: %v", name, sl.No, err, wantFree2)
		}
		st := s.SlotStatuses()
		if st[0].Free || st[1].Free != wantFree2 {
			t.Errorf("%s: slot status %+v", name, st)
		}
	}
	check("registered: popup window on top", &Snapshot{Slots: slots, AllSlots: slots, Procs: procs,
		Wins:     []Window{win(0x20, 10, popup), win(0x10, 10, slots[0].Rect), away},
		Reserved: []Reservation{{Slot: 1, PID: 10}}}, true)
	// Unregistered (before adoption), or the registered slot is on a yielded monitor (registration does not count):
	// the first in Z order is the popup window, which also occupies only its own slot
	check("unregistered", &Snapshot{Slots: slots, AllSlots: slots, Procs: procs,
		Wins: []Window{win(0x20, 10, popup), win(0x10, 10, slots[0].Rect), away}}, true)
	// Main window closed, only a normal popup window left: a single window wider than the slot occupies only its own
	// slot (by geometry)
	check("only a popup window left after the main window closed", &Snapshot{Slots: slots, AllSlots: slots, Procs: procs,
		Wins:     []Window{win(0x20, 10, popup), away},
		Reserved: []Reservation{{Slot: 1, PID: 10}}}, true)
	// For comparison: a single window the size of a slot, moved between two slots (about 47% into slot 2), occupies
	// both as usual
	check("single window across two slots", &Snapshot{Slots: slots, AllSlots: slots, Procs: procs,
		Wins: []Window{win(0x21, 10, geom.Rect{X: 2860, W: 637, H: 1552}), away}}, false)
	// DevTools reach into slot 2: they are not a popup window of the instance, which then has only its main window
	// and goes by the 10% threshold as usual, and the DevTools window itself occupies slot 2 as usual
	devtools := win(0x22, 10, popup)
	devtools.Title = "DevTools - localhost:5181/"
	check("DevTools reaching into the neighboring slot", &Snapshot{Slots: slots, AllSlots: slots, Procs: procs,
		Wins:     []Window{devtools, win(0x10, 10, slots[0].Rect), away},
		Reserved: []Reservation{{Slot: 1, PID: 10}}}, false)
}

// A single-window instance the user maximized or stretched (for example over the whole right monitor after "Bring to
// front") must not count as stacked and occupy one slot only, otherwise the other slots on that monitor look free and
// a new instance is placed under the window the user is looking at.
func TestMaximizedNotStacked(t *testing.T) {
	slots := tRightSlots
	name, _ := instance.UserDirName(instance.PortMin)
	procs := map[uint32]*Proc{10: {Args: instance.Args{Main: true, Pipe: true, UserDir: name}}}
	win := func(h uintptr, f geom.Rect, zoomed bool) Window {
		return Window{HWND: h, PID: 10, Zoomed: zoomed, WinInfo: WinInfo{Visible: true, Title: "t", Class: "Chrome_WidgetWin_1", Frame: f}}
	}
	maxed := geom.Rect{X: 2560, W: 2560, H: 1552}
	cases := []struct {
		name string
		wins []Window
	}{
		{"maximized", []Window{win(0x10, maxed, true)}},
		{"stretched over the whole right monitor (not maximized)", []Window{win(0x10, maxed, false)}},
		{"has a popup window, main window maximized", []Window{win(0x20, geom.Rect{X: 2560, W: 758, H: 1552}, false), win(0x10, maxed, true)}},
	}
	for _, c := range cases {
		s := &Snapshot{Slots: slots, AllSlots: slots, Procs: procs, Wins: c.wins, Reserved: []Reservation{{Slot: 1, PID: 10}}}
		if free := s.FreeSlots(nil); len(free) != 0 {
			t.Errorf("%s: free slots %v, want the whole monitor occupied", c.name, free)
		}
		for _, st := range s.SlotStatuses() {
			if st.Free {
				t.Errorf("%s: slot %d shows as free", c.name, st.No)
			}
		}
	}
}

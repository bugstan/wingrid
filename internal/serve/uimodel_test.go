package serve

import (
	"strings"
	"testing"
	"time"

	"github.com/bugstan/wingrid/internal/alloc"
	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/state"
	"github.com/bugstan/wingrid/internal/ui"
	"github.com/bugstan/wingrid/internal/winmgr"
)

func TestUISnapshot(t *testing.T) {
	now := time.UnixMilli(10_000_000)
	st := StatusView{
		Slots: []winmgr.SlotStatus{
			{Slot: geom.Slot{No: 1, Device: "DISPLAY1"}, Occupants: []winmgr.Occupant{{Port: 9534}}},
			{Slot: geom.Slot{No: 2, Device: "DISPLAY1"}, Occupants: []winmgr.Occupant{{Port: 9535}}},
			{Slot: geom.Slot{No: 3, Device: "DISPLAY1"}, Free: true},
			{Slot: geom.Slot{No: 4, Device: "DISPLAY9"}, Occupants: []winmgr.Occupant{{Process: "Telegram.exe"}}},
			{Slot: geom.Slot{No: 5, Device: "DISPLAY9"}, Occupants: []winmgr.Occupant{{Port: 9536}}},
			{Slot: geom.Slot{No: 6, Device: "DISPLAY9"}, Yielded: true, Free: true},
			// Instances that could not be moved after a yield and wait in place are still marked by their state
			{Slot: geom.Slot{No: 7, Device: "DISPLAY9"}, Yielded: true, Occupants: []winmgr.Occupant{{Port: 9534}}},
			{Slot: geom.Slot{No: 8, Device: "DISPLAY9"}, Yielded: true, Occupants: []winmgr.Occupant{{Port: 9535}}},
			// Only ordinary windows on a yielded monitor: still yielded
			{Slot: geom.Slot{No: 9, Device: "DISPLAY9"}, Yielded: true, Free: true, Occupants: []winmgr.Occupant{{Process: "Telegram.exe"}}},
		},
		Instances: []InstView{
			{Port: 9534, StartedAt: 10_000_000 - 90_000, Reg: &state.Inst{Owner: "agentA", Slot: 1, Version: "Chrome/154"}, Windows: []WinView{{Slot: 1}}},
			{Port: 9535, Reg: &state.Inst{Owner: "agentB", Slot: 2, Hold: true}, Flags: []string{"hold"}},
			{Port: 9536, Flags: []string{"unregistered", "orphan"}},
			{Port: 9533, IdleMS: 700_000, Flags: []string{"unregistered", "idle"}},
		},
		Locks: map[string]*state.LockState{"rec": {Holders: []state.Holder{{Port: 9534, Owner: "agentA"}}, Queue: []state.Holder{{Port: 9535}}},
			"site-74": {Queue: []state.Holder{{Port: 9536}}}, "site-65": {}},
		Yielded: []string{"DISPLAY9"},
		Serve:   &ServeView{StartedAt: 10_000_000 - 60_000},
		Notices: []string{"a"},
	}
	s := UISnapshot(st, now)
	kinds := []string{}
	for _, v := range s.Slots {
		kinds = append(kinds, v.Kind)
	}
	want := []string{ui.KindInstance, ui.KindHold, ui.KindFree, ui.KindUser, ui.KindBad, ui.KindYielded, ui.KindInstance, ui.KindHold, ui.KindYielded}
	if len(kinds) != len(want) {
		t.Fatalf("slot colors %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("slot colors %v, want %v", kinds, want)
		}
	}
	a := s.Instances[0]
	if a.Owner != "agentA" || a.Slot != 1 || a.Status != "Running" || a.Uptime != 90*time.Second || a.Version != "Chrome/154" {
		t.Errorf("instance A: %+v", a)
	}
	if b := s.Instances[1]; !b.Hold || b.Owner != "agentB" {
		t.Errorf("instance B: %+v", b)
	}
	if c := s.Instances[2]; c.Owner != "Unregistered" || c.Status != "Error: pipe broken" {
		t.Errorf("instance C: %+v", c)
	}
	if d := s.Instances[3]; d.Status != "Idle 11 min" || d.Idle != 700*time.Second {
		t.Errorf("instance D: %+v", d)
	}
	if l := s.Locks[0]; len(s.Locks) != 2 || l.Name != "rec" || l.Holder != "9534 agentA" || l.Queue != 1 || s.Locks[1].Name != "site-74" || s.Locks[1].Holder != "" || s.Locks[1].Queue != 1 {
		t.Errorf("locks: %+v", s.Locks)
	}
	if s.ServeUptime != time.Minute || s.Notices[0] != "a" {
		t.Errorf("%+v", s)
	}
}

func TestUICleanupStatus(t *testing.T) {
	now := time.Date(2026, 9, 30, 10, 0, 0, 0, time.Local)
	for _, tc := range []struct {
		view InstView
		want string
	}{
		{InstView{LastRequestAt: now.Add(-time.Minute).UnixMilli(), CleanupAt: now.Add(time.Minute).UnixMilli()}, "Auto-cleanup at 10:01:00 or later"},
		{InstView{CleanupAt: now.UnixMilli()}, "Auto-cleanup due, waiting for the next check"},
		{InstView{Keep: true, CleanupReason: "kept until closed manually"}, "Auto-cleanup: kept until closed manually"},
		{InstView{CleanupReason: "request in progress"}, "Auto-cleanup: request in progress"},
	} {
		got := UISnapshot(StatusView{Instances: []InstView{tc.view}}, now).Instances[0]
		if got.CleanupStatus != tc.want || got.Keep != tc.view.Keep {
			t.Fatalf("%+v, want %s", got, tc.want)
		}
		if tc.view.LastRequestAt > 0 && got.LastRequest != "Last request: 09:59:00" {
			t.Fatal(got.LastRequest)
		}
	}
}

func TestUISnapshotMonitorsAndQueue(t *testing.T) {
	st := StatusView{
		Monitors: []alloc.Monitor{
			{Monitor: geom.Monitor{Device: "DISPLAY1", RefreshHz: 240, Adapter: "Intel(R) Graphics", Position: "Right", Vendor: "AUO", Builtin: true, SizeInch: 16,
				Bounds: geom.Rect{X: 2560, W: 2560, H: 1600}, Work: geom.Rect{X: 2560, W: 2560, H: 1552}}, Slots: 4, AllSlots: 4},
			{Monitor: geom.Monitor{Device: "DISPLAY5", RefreshHz: 120, Primary: true, Position: "Center", Vendor: "AOC", Name: "M27Q100", SizeInch: 27,
				Work: geom.Rect{W: 2560, H: 1392}}, Yielded: true, AllSlots: 4},
			{Monitor: geom.Monitor{Device: "DISPLAY9", RefreshHz: 119.88, Adapter: "DisplayLink USB Device", Position: "Left", Name: "S27A1-B27C2",
				Work: geom.Rect{X: -1440, Y: -402, W: 1440, H: 2512}}, Yielded: true, AllSlots: 4},
		},
		Queue:   []QueueView{{Position: 1, Group: "rec-1", Size: 2, Arrived: 1, MinHz: 120, Owners: []string{"a"}}},
		Notices: []string{"n1", "n2", "n3"},
	}
	s := UISnapshot(st, time.Now())
	// All monitors (including the primary one that is not open): the label is position + model + refresh rate, the menu uses the full name
	want := []ui.ScreenView{
		{Device: "DISPLAY1", Rect: geom.Rect{X: 2560, W: 2560, H: 1552}, Caption: "Right · AUO · 240 Hz", Name: "Right · AUO (16\", built-in, DISPLAY1)",
			Bounds: geom.Rect{X: 2560, W: 2560, H: 1600}, SizeInch: 16},
		{Device: "DISPLAY5", Rect: geom.Rect{W: 2560, H: 1392}, Caption: "Center · AOC M27Q100 · 120 Hz", Name: "Center · AOC M27Q100 (27\", primary, DISPLAY5)", Primary: true, Yielded: true, SizeInch: 27},
		{Device: "DISPLAY9", Rect: geom.Rect{X: -1440, Y: -402, W: 1440, H: 2512}, Caption: "Left · S27A1-B27C2 · 119.88 Hz", Name: "Left · S27A1-B27C2 (DISPLAY9)", Yielded: true},
	}
	if len(s.Screens) != len(want) {
		t.Fatalf("monitors: %+v", s.Screens)
	}
	for i := range want {
		if s.Screens[i] != want[i] {
			t.Errorf("monitor %d: %+v, want %+v", i, s.Screens[i], want[i])
		}
	}
	if n := s.Notices; len(n) != 4 || !strings.Contains(n[3], "Queue position 1") {
		t.Fatalf("waiting requests should follow the notices: %v", n)
	}
}

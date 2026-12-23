package winmgr

import (
	"errors"
	"testing"

	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/instance"
)

func TestOrdinaryWindowsDoNotBlockSlots(t *testing.T) {
	slots := []geom.Slot{{No: 1, Rect: geom.Rect{W: 800, H: 1000}}, {No: 2, Rect: geom.Rect{X: 800, W: 800, H: 1000}}}
	s := &Snapshot{Slots: slots, AllSlots: slots, Procs: map[uint32]*Proc{}}
	s.Wins = []Window{{HWND: 1, PID: 1, WinInfo: WinInfo{Visible: true, Title: "File Explorer", Frame: slots[0].Rect}}}
	got, err := s.PickSlot(0, 0, nil)
	if err != nil || got.No != 2 {
		t.Fatalf("an unobstructed slot should come first: %+v %v", got, err)
	}
	s.Wins = append(s.Wins, Window{HWND: 2, PID: 2, WinInfo: WinInfo{Visible: true, Title: "Telegram", Frame: slots[1].Rect}})
	got, err = s.PickSlot(0, 0, nil)
	if err != nil || got.No != 1 {
		t.Fatalf("ordinary windows over the slots must not cause waiting: %+v %v", got, err)
	}
	for _, v := range s.SlotStatuses() {
		if !v.Free || len(v.Occupants) != 1 {
			t.Fatalf("the status should still list ordinary windows: %+v", v)
		}
	}
	name, _ := instance.UserDirName(instance.PortMin)
	s.Procs[1] = &Proc{Args: instance.Args{Main: true, Pipe: true, UserDir: name}}
	got, err = s.PickSlot(0, 0, nil)
	if err != nil || got.No != 2 {
		t.Fatalf("an instance must not be covered: %+v %v", got, err)
	}
	if _, err = s.PickSlot(1, 0, nil); err == nil {
		t.Fatal("an explicit slot number must not cover an instance")
	}
	got, err = s.PickSlot(1, 0, map[uintptr]bool{1: true})
	if err != nil || got.No != 1 {
		t.Fatal("the instance's own restore should ignore itself")
	}
	if s.SlotStatuses()[0].Free {
		t.Fatal("wrong status for a slot occupied by an instance")
	}
}

// The slot of a registered instance stays occupied while its window is minimized or on another virtual desktop (not
// visible).
func TestReservedSlotsStayOccupiedWhenWindowHidden(t *testing.T) {
	slots := []geom.Slot{{No: 1, Rect: geom.Rect{W: 800, H: 1000}}, {No: 2, Rect: geom.Rect{X: 800, W: 800, H: 1000}}}
	s := &Snapshot{Slots: slots, AllSlots: slots, Procs: map[uint32]*Proc{}}
	// Instance PID 7 is in slot 1 with its window minimized (excluded by Eligible).
	s.Wins = []Window{{HWND: 7, PID: 7, WinInfo: WinInfo{Visible: true, Iconic: true, Title: "instance", Frame: slots[0].Rect}}}
	s.Reserved = []Reservation{{Slot: 1, PID: 7}}
	got, err := s.PickSlot(0, 0, nil)
	if err != nil || got.No != 2 {
		t.Fatalf("the slot of a minimized instance must not be assigned again: %+v %v", got, err)
	}
	if _, err = s.PickSlot(1, 0, nil); err == nil {
		t.Fatal("an explicit slot number must not take the slot of a registered instance either")
	}
	if got, err = s.PickSlot(1, 0, map[uintptr]bool{7: true}); err != nil {
		t.Fatalf("the instance's own restore should ignore its own registration: %+v %v", got, err)
	}
	s.Reserved = append(s.Reserved, Reservation{Slot: 2, PID: 8})
	if _, err = s.PickSlot(0, 0, nil); !errors.As(err, new(ErrSlotsFull)) {
		t.Fatalf("slots all taken by registrations should report full: %v", err)
	}
}

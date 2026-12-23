package winmgr

import (
	"testing"

	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/instance"
)

// The status agrees with slot picking: the slot of a registered instance whose window is not visible shows as
// occupied and names the instance.
func TestSlotStatusesCountReserved(t *testing.T) {
	slots := []geom.Slot{{No: 1, Rect: geom.Rect{W: 800, H: 1000}}, {No: 2, Rect: geom.Rect{X: 800, W: 800, H: 1000}}}
	name, _ := instance.UserDirName(instance.PortMin)
	s := &Snapshot{Slots: slots, AllSlots: slots, Procs: map[uint32]*Proc{7: {Args: instance.Args{Main: true, Pipe: true, UserDir: name}}}}
	s.Reserved = []Reservation{{Slot: 1, PID: 7}}
	st := s.SlotStatuses()
	if st[0].Free || len(st[0].Occupants) != 1 || st[0].Occupants[0].PID != 7 || st[0].Occupants[0].Port != instance.PortMin {
		t.Fatalf("slot taken by a registration not shown: %+v", st[0])
	}
	if !st[1].Free {
		t.Fatalf("unrelated slot should be free: %+v", st[1])
	}
	// An instance whose window is visible is not listed twice.
	s.Wins = []Window{{HWND: 7, PID: 7, WinInfo: WinInfo{Visible: true, Title: "instance", Frame: slots[0].Rect}}}
	if st = s.SlotStatuses(); len(st[0].Occupants) != 1 {
		t.Fatalf("listed twice: %+v", st[0].Occupants)
	}
}

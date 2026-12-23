package winmgr

import (
	"reflect"
	"testing"

	"github.com/bugstan/wingrid/internal/geom"
)

func TestParseSlotRects(t *testing.T) {
	got, err := ParseSlotRects("0,0,900,1400; -10, 5 ,800,1300@DISPLAY9")
	want := []SlotSpec{{Rect: geom.Rect{X: 0, Y: 0, W: 900, H: 1400}}, {Rect: geom.Rect{X: -10, Y: 5, W: 800, H: 1300}, Device: "DISPLAY9"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("→ %v %v, want %v", got, err, want)
	}
	for _, s := range []string{"", "1,2,3", "1,2,3,4,5", "a,0,1,1", "0,0,0,10", "0,0,10,-1", "0,0,10,10;", "0,0,10,10@"} {
		if _, err := ParseSlotRects(s); err == nil {
			t.Errorf("%q should fail", s)
		}
	}
}

func TestFixedSlots(t *testing.T) {
	mons := []geom.Monitor{
		{Device: "DISPLAY1", Primary: true, Bounds: geom.Rect{W: 2560, H: 1440}, Scale: 1.25},
		{Device: "DISPLAY2", Bounds: geom.Rect{X: 2560, W: 2560, H: 1440}, Scale: 1},
	}
	slots, notes := FixedSlots([]SlotSpec{{Rect: geom.Rect{X: 1660, Y: 0, W: 900, H: 1400}}, {Rect: geom.Rect{X: 2600, Y: 0, W: 700, H: 1100}}, {Rect: geom.Rect{X: 2500, Y: 0, W: 200, H: 200}}}, mons)
	want := []geom.Slot{
		{No: 1, Device: "DISPLAY1", Rect: geom.Rect{X: 1660, W: 900, H: 1400}, Logical: geom.Size{W: 600, H: 933}, Viewport: geom.Size{W: 595, H: 901}},
		{No: 2, Device: "DISPLAY2", Rect: geom.Rect{X: 2600, W: 700, H: 1100}, Logical: geom.Size{W: 466, H: 733}, Viewport: geom.Size{W: 462, H: 701}},
		{No: 3, Device: "DISPLAY1", Rect: geom.Rect{X: 2500, W: 200, H: 200}, Logical: geom.Size{W: 133, H: 133}, Viewport: geom.Size{W: 128, H: 101}}, // across monitors: takes the first; the logical size always uses DeviceScale, whatever the monitor scale
	}
	if !reflect.DeepEqual(slots, want) || len(notes) != 1 {
		t.Errorf("→ %+v %v\nwant %+v", slots, notes, want)
	}
}

// @DISPLAYn: an off-screen slot is attributed to the given monitor (its refresh rate applies); if that is not
// connected, the position decides and a note says so.
func TestFixedSlotsDevice(t *testing.T) {
	mons := []geom.Monitor{
		{Device: "DISPLAY5", Primary: true, Bounds: geom.Rect{W: 2560, H: 1440}},
		{Device: "DISPLAY9", Bounds: geom.Rect{X: -1440, Y: -402, W: 1440, H: 2560}},
	}
	slots, notes := FixedSlots([]SlotSpec{{Rect: geom.Rect{X: -9000, W: 720, H: 1256}, Device: "DISPLAY9"}, {Rect: geom.Rect{X: -9000, W: 720, H: 1256}, Device: "DISPLAY7"}}, mons)
	if slots[0].Device != "DISPLAY9" || slots[1].Device != "DISPLAY5" || len(notes) != 2 {
		t.Fatalf("%+v %v", slots, notes)
	}
}

func TestWithoutReserved(t *testing.T) {
	free := []geom.Slot{{No: 1}, {No: 2}, {No: 3}}
	res := []Reservation{{Slot: 2, PID: 10}, {Slot: 3, PID: 11}}
	if got := WithoutReserved(free, res, nil); !reflect.DeepEqual(got, []geom.Slot{{No: 1}}) {
		t.Errorf("slots held by registrations should be removed: %v", got)
	}
	if got := WithoutReserved(free, res, map[uint32]bool{11: true}); !reflect.DeepEqual(got, []geom.Slot{{No: 1}, {No: 3}}) {
		t.Errorf("the instance's own registration should be ignored: %v", got)
	}
	if got := WithoutReserved(free, nil, nil); !reflect.DeepEqual(got, free) {
		t.Errorf("without registrations the list should come back unchanged: %v", got)
	}
}

// Yield records are stored as DISPLAYn@device instance: the effective list and the notes in Take must convert them to
// current device names before comparing (the same for the fixed slots of development instances and the note about the
// primary monitor).
func TestEffectiveYieldRecordFormat(t *testing.T) {
	mons := []geom.Monitor{
		{Device: "DISPLAY1", Primary: true, ID: "A\\1", TargetRead: true, Label: "Center"},
		{Device: "DISPLAY2", ID: "B\\2", TargetRead: true, Label: "Right"},
	}
	eff, notes := effectiveYield(mons, []string{"DISPLAY2@B\\2"}, nil, false)
	if len(eff) != 1 || eff[0] != "DISPLAY2" {
		t.Errorf("development instance (primary not yielded by default): effective %v, want [DISPLAY2]", eff)
	}
	if len(notes) != 1 || notes[0] != "Right is yielded, no slots assigned" {
		t.Errorf("development instance notes: %q", notes)
	}
	// Primary monitor yielded explicitly (not by default): the note should say "yielded"
	eff, notes = effectiveYield(mons, []string{"DISPLAY1@A\\1"}, nil, true)
	if len(eff) != 1 || eff[0] != "DISPLAY1" || len(notes) != 1 || notes[0] != "Center is yielded, no slots assigned" {
		t.Errorf("primary yielded explicitly: effective %v, notes %q", eff, notes)
	}
	// Primary monitor yielded by default
	if _, notes = effectiveYield(mons, nil, nil, true); len(notes) != 1 || notes[0] != "Center is the primary monitor, yielded by default, no slots assigned (open it with reclaim)" {
		t.Errorf("primary yielded by default: notes %q", notes)
	}
}

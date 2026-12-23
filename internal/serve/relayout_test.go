package serve

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"testing"

	"github.com/bugstan/wingrid/internal/alloc"
	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/winmgr"
)

// A move of only the instances on yielded monitors (PlanEvacuation, a partial plan) must not replace the whole waiting list:
// 9534, waiting since a monitor change (its slot no longer exists), is outside this plan; replacing would empty the list and retryEvacuations would no longer look for a slot for it.
func TestPartialEvacuationKeepsWaiting(t *testing.T) {
	got := nextEvacuating([]int{9534}, map[int]int{9535: 3}, nil, false)
	if fmt.Sprint(got) != "[9534]" {
		t.Errorf("waiting list after a partial move: %v, want [9534]", got)
	}
	// Ports moved by a partial move leave the list, newly waiting ones join it
	got = nextEvacuating([]int{9534, 9535}, map[int]int{9535: 3}, []int{9536}, false)
	if fmt.Sprint(got) != "[9534 9536]" {
		t.Errorf("partial move: %v, want [9534 9536]", got)
	}
	// The result of a relayout of all instances (Relayout) replaces the list
	got = nextEvacuating([]int{9534}, map[int]int{9534: 2}, []int{9537}, true)
	if fmt.Sprint(got) != "[9537]" {
		t.Errorf("full relayout: %v, want [9537]", got)
	}
}

// placeAll must not put an instance into a slot allocated to a queued request whose instance is not registered yet: the new instance would be placed there too and two instance windows would overlap.
func TestPlaceAllSkipsPendingSlots(t *testing.T) {
	slots := []geom.Slot{{No: 1}, {No: 2}, {No: 3}}
	// 9534 is in slot 1; 9535 is in no slot; slot 2 is allocated to the request of port 9540
	got := placeAllPlan([]int{9534, 9535}, []int{1, 0}, map[int]bool{}, map[int]int{2: 9540}, slots)
	if fmt.Sprint(got) != "[1 3]" {
		t.Errorf("assigned %v, want [1 3]", got)
	}
	// An instance already registered in that slot under that port (after registration, before pending is released) is the request itself and does not count as occupying it
	got = placeAllPlan([]int{9540}, []int{2}, map[int]bool{}, map[int]int{2: 9540}, slots)
	if fmt.Sprint(got) != "[2]" {
		t.Errorf("own pending slot: %v, want [2]", got)
	}
}

// Paths that change slots (relayout after monitor changes, moves on yield / reclaim, retries of waiting moves, slot choice of window tracking for restores,
// queue grants, place / placeAll) must hold the same layoutMu; choosing from separate old snapshots would put two instances into one slot.
// Static check that the function body of each path locks layoutMu.
func TestSlotChangingPathsHoldLayoutLock(t *testing.T) {
	locks := func(file, fn string) (found, locked bool) {
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Name.Name != fn || fd.Body == nil {
				continue
			}
			found = true
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "Lock" {
					if inner, ok := sel.X.(*ast.SelectorExpr); ok && inner.Sel.Name == "layoutMu" {
						locked = true
					}
				}
				return true
			})
		}
		return found, locked
	}
	for _, c := range [][2]string{
		{"relayout.go", "relayout"},
		{"relayout.go", "evacuateAfterPrune"},
		{"relayout.go", "retryEvacuations"},
		{"relayout.go", "pickRestoreSlot"},
		{"yield.go", "setYield"},
		{"place.go", "place"},
		{"place.go", "placeAll"},
		{"alloc.go", "allocPass"},
		{"alloc.go", "allocFixed"},
	} {
		found, locked := locks(c[0], c[1])
		switch {
		case !found:
			t.Errorf("%s has no function %s", c[0], c[1])
		case !locked:
			t.Errorf("%s changes slots without holding layoutMu", c[1])
		}
	}
}

// Between the allocation and the registration a monitor change caused a relayout, and slot 5 went from the left to the right monitor. If the instance were placed
// by the rectangle of the allocation and registered by the number, the window would stay in the old rectangle for good, because window tracking only compares
// it with the slot rectangle or the last placement (winmgr.Misplaced), while the monitor is reported by the new number.
func TestRegisterSlotAfterRenumber(t *testing.T) {
	got := geom.Slot{No: 5, Device: "DISPLAY9", Rect: geom.Rect{X: -1440, W: 718, H: 1254}}
	cur := []geom.Slot{
		{No: 4, Device: "DISPLAY1", Rect: geom.Rect{X: 2560 + 3*641, W: 637, H: 1552}},
		{No: 5, Device: "DISPLAY1", Rect: geom.Rect{X: 2560 + 4*641, W: 637, H: 1552}},
	}
	mons := []geom.Monitor{{Device: "DISPLAY1", RefreshHz: 120}, {Device: "DISPLAY9", RefreshHz: 120}}
	one := alloc.Need{N: 1}
	if winmgr.Misplaced(winmgr.Observe{Frame: got.Rect}, cur[1].Rect, &got.Rect) {
		t.Fatal("precondition: window tracking does not restore a window that stays where it was last placed")
	}
	sl, moved := registerSlot(got, cur, cur, mons, one)
	if !moved || sl != cur[1] {
		t.Fatalf("should move to slot 5 of the new layout: moved=%v %+v", moved, sl)
	}
	// Slot unchanged: do not move
	if sl, moved := registerSlot(cur[0], cur, cur, mons, one); moved || sl != cur[0] {
		t.Fatalf("an unchanged slot should not be moved: %v %+v", moved, sl)
	}
	// The new layout has no such number (or it is on a yielded monitor): do not move, window tracking restores the window because its slot is gone
	if sl, moved := registerSlot(geom.Slot{No: 7, Device: "DISPLAY9", Rect: got.Rect}, cur, cur, mons, one); moved || sl.No != 7 {
		t.Fatalf("a number missing from the new layout should not be moved: %v %+v", moved, sl)
	}
}

// Moving must not break the constraints of the request. If the monitor of the new slot with the same number is too slow, or the slot is on another monitor for
// a group request (the group must share a monitor), do not move: stay in the rectangle that was valid at the allocation and leave it to the relayout or
// auto-restore. If only the rectangle changed on the same monitor, a group request moves as usual.
func TestRegisterSlotKeepsConstraints(t *testing.T) {
	got := geom.Slot{No: 5, Device: "DISPLAY9", Rect: geom.Rect{X: -1440, W: 718, H: 1254}}
	cur := []geom.Slot{{No: 5, Device: "DISPLAY1", Rect: geom.Rect{X: 2560, W: 637, H: 1552}}}
	slow := []geom.Monitor{{Device: "DISPLAY1", RefreshHz: 60}, {Device: "DISPLAY9", RefreshHz: 120}}
	if _, moved := registerSlot(got, cur, cur, slow, alloc.Need{N: 1, MinHz: 120}); moved {
		t.Error("the new slot with the same number is on a 60 Hz monitor, below 120 Hz, and should not be used")
	}
	fast := []geom.Monitor{{Device: "DISPLAY1", RefreshHz: 120}, {Device: "DISPLAY9", RefreshHz: 120}}
	group := alloc.Need{N: 2, MinHz: 120}
	if _, moved := registerSlot(got, cur, cur, fast, group); moved {
		t.Error("the slot of a group request is on another monitor; moving could split the group and should not happen")
	}
	same := []geom.Slot{{No: 5, Device: "DISPLAY9", Rect: geom.Rect{X: -1440, Y: 1258, W: 718, H: 1254}}}
	if sl, moved := registerSlot(got, same, same, fast, group); !moved || sl != same[0] {
		t.Errorf("a group request whose rectangle changed on the same monitor should move: %v %+v", moved, sl)
	}
}

// While a monitor change is debounced, the snapshot already has the new layout but the relayout has not run (the applied layout is still the old one): do not
// move, since that would stack windows for a moment and the relayout would move them again. Move only when the applied layout and the current snapshot
// agree on this number (the relayout has run with the new layout).
func TestRegisterSlotWaitsForRelayout(t *testing.T) {
	got := geom.Slot{No: 5, Device: "DISPLAY9", Rect: geom.Rect{X: -1440, W: 718, H: 1254}}
	cur := []geom.Slot{{No: 5, Device: "DISPLAY1", Rect: geom.Rect{X: 2560, W: 637, H: 1552}}}
	mons := []geom.Monitor{{Device: "DISPLAY1", RefreshHz: 120}, {Device: "DISPLAY9", RefreshHz: 120}}
	if _, moved := registerSlot(got, []geom.Slot{got}, cur, mons, alloc.Need{N: 1}); moved {
		t.Error("the relayout has not run (the applied layout is still that of the allocation), should not move")
	}
}

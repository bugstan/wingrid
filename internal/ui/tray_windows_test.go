package ui

import "testing"

// The snapshot is a cache that a call refreshes in the background. Without a call while the mouse arrives, the menu would show the state of
// the last time the panel or the menu was open.
func TestMouseMoveRefreshesSnapshot(t *testing.T) {
	calls := 0
	tr := &Tray{pop: &popup{}, logf: t.Logf, snap: func() Snapshot { calls++; return Snapshot{} }}
	tr.proc(wmTrayCB, 0, 0x0200)
	if calls != 1 {
		t.Errorf("%d calls of snap", calls)
	}
}

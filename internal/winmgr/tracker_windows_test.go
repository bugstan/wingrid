package winmgr

import "testing"

// When a port was reused by a new instance, the cleanup for the old instance's exit must not remove the tracking of
// the new one.
func TestTrackerRemoveIfChecksPID(t *testing.T) {
	tr := &Tracker{items: map[int]*tracked{}}
	tr.Set(9533, Tracked{PID: 2})
	tr.RemoveIf(9533, 1) // the old instance (PID 1) exits
	if tr.items[9533] == nil {
		t.Fatal("removed the new instance that reused the port")
	}
	tr.RemoveIf(9533, 2)
	if tr.items[9533] != nil {
		t.Fatal("the same instance should be removed")
	}
}

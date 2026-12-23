package winmgr

import (
	"testing"
	"time"
)

// While StartTracker is starting, the hook thread pumps messages as soon as the hooks are installed and reads current
// in the WinEvent callback; current must be written before the hook thread starts, otherwise the read in the callback
// and the write in StartTracker are a data race (detected only when built with -race and when window events of other
// processes arrive within the startup window; starting and stopping repeatedly raises the odds; without -race this
// test only checks that it can be started and stopped repeatedly).
func TestStartTrackerCurrentWrittenBeforeHooks(t *testing.T) {
	for i := 0; i < 40; i++ {
		tr, err := StartTracker(Callbacks{})
		if err != nil {
			t.Fatalf("start %d: %v", i+1, err)
		}
		time.Sleep(20 * time.Millisecond)
		tr.Close()
	}
}

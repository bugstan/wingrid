// Package syswatch watches for session lock and screen off and provides keep-awake requests. Monitor changes are found by
// polling in serve, this package does not watch for them.
//
// The Windows implementation is in *_windows.go; other platforms use the stubs in syswatch_other.go, so the pure logic
// can be tested there.
package syswatch

import (
	"sync"
	"time"
)

// Kinds of events.
const (
	KindLock       = "lock"        // session locked (WTS_SESSION_LOCK)
	KindDisplayOff = "display-off" // screen off (GUID_CONSOLE_DISPLAY_STATE became 0)
)

// Event is a system event; Detail is a readable description (the message and parameter that triggered it).
type Event struct {
	Kind   string
	At     time.Time
	Detail string
}

// State is the live state of the session. Locked follows the lock / unlock notifications (a session already locked
// before serve started comes from the initial query); ScreenOff follows the last GUID_CONSOLE_DISPLAY_STATE
// notification (the system sends the current state at once on registration; dimmed is not off). While the session is
// locked or the screen is off, vertical sync of the display does not work, so the timing of a recording does not
// represent the real display.
type State struct {
	Locked    bool
	ScreenOff bool
}

// Status holds the latest State: written by the message thread, read by other goroutines.
type Status struct {
	mu sync.Mutex
	s  State
	// InitErr is the error of the initial lock query at startup (written before Watch returns, read-only afterwards).
	// On an error the session is assumed unlocked, corrected by the next lock / unlock notification.
	InitErr error
}

// Get returns the current state.
func (st *Status) Get() State {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.s
}

// Set stores the current state (used by the message thread, and by tests to simulate a locked session).
func (st *Status) Set(s State) {
	st.mu.Lock()
	st.s = s
	st.mu.Unlock()
}

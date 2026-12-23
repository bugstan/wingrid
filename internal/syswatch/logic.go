package syswatch

import (
	"fmt"
	"time"

	"github.com/bugstan/wingrid/internal/i18n"
)

// Messages and parameters (platform independent; pure logic and tests need them too).
const (
	wmWTSSessionChange = 0x02B1
	wtsSessionLock     = 0x7
	wtsSessionUnlock   = 0x8

	wtsInfoExLevel1       = 1 // WTSINFOEXW.Level
	wtsSessionStateLock   = 0 // WTSINFOEX_LEVEL1_W.SessionFlags: WTS_SESSIONSTATE_LOCK
	wtsSessionStateUnlock = 1 // WTS_SESSIONSTATE_UNLOCK

	wmPowerBroadcast      = 0x0218
	pbtPowerSettingChange = 0x8013
	displayStateOff       = 0
	displayStateOn        = 1
	displayStateDimmed    = 2
	displayStateUnknown   = -1
)

// tracker is the state machine of the message loop: it turns raw messages into events. Used only on the message thread,
// without locking.
type tracker struct {
	display int  // last display power state; displayStateUnknown until one arrives
	locked  bool // whether the session is locked: from the initial query, then updated by lock / unlock notifications
}

func newTracker() *tracker {
	return &tracker{display: displayStateUnknown}
}

// session handles WM_WTSSESSION_CHANGE: lock / unlock update the lock state; only a lock is reported.
func (t *tracker) session(code uint32, now time.Time) (Event, bool) {
	switch code {
	case wtsSessionLock:
		t.locked = true
		return Event{Kind: KindLock, At: now, Detail: "WTS_SESSION_LOCK"}, true
	case wtsSessionUnlock:
		t.locked = false
	}
	return Event{}, false
}

// initialLock records the lock state queried at startup (not a change, so no event).
func (t *tracker) initialLock(locked bool) { t.locked = locked }

// state returns the current session state.
func (t *tracker) state() State {
	return State{Locked: t.locked, ScreenOff: t.display == displayStateOff}
}

// lockedFromSessionFlags interprets the result of WTSQuerySessionInformation(WTSSessionInfoEx): level must be 1 and
// SessionFlags WTS_SESSIONSTATE_LOCK / UNLOCK (the two values are swapped on Windows 7 / Server 2008 R2, but this tool
// runs only on Windows 11); anything else means the state cannot be read.
func lockedFromSessionFlags(level uint32, flags int32) (bool, error) {
	if level != wtsInfoExLevel1 {
		return false, fmt.Errorf(i18n.T("WTSINFOEX level %d", "WTSINFOEX 级别 %d"), level)
	}
	switch flags {
	case wtsSessionStateLock:
		return true, nil
	case wtsSessionStateUnlock:
		return false, nil
	}
	return false, fmt.Errorf(i18n.T("SessionFlags=%d (unknown)", "SessionFlags=%d（未知）"), flags)
}

// displayState handles GUID_CONSOLE_DISPLAY_STATE: an event only when the screen turns off. On registration the system
// sends the current state at once; that one is only recorded, not reported (it is not a change).
func (t *tracker) displayState(state uint32, now time.Time) (Event, bool) {
	s := int(state)
	initial := t.display == displayStateUnknown
	if s == t.display {
		return Event{}, false
	}
	t.display = s
	if initial || s != displayStateOff {
		return Event{}, false
	}
	return Event{Kind: KindDisplayOff, At: now, Detail: fmt.Sprintf("GUID_CONSOLE_DISPLAY_STATE=%d", s)}, true
}

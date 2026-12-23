//go:build cgo

package syswatch

import (
	"context"
	"time"

	"github.com/bugstan/wingrid/internal/mac"
)

// pollInterval is how often the session state is read.
const pollInterval = 500 * time.Millisecond

// Watch polls whether the session is locked and whether the primary display is asleep.
func Watch(ctx context.Context) (<-chan Event, *Status, error) {
	st := &Status{}
	locked, off, err := mac.Session()
	st.InitErr = err
	st.Set(State{Locked: locked, ScreenOff: off})
	q := newQueue(ctx)
	go func() {
		defer q.close()
		tick := time.NewTicker(pollInterval)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-tick.C:
				locked, off, err := mac.Session()
				if err != nil {
					continue
				}
				last := st.Get()
				st.Set(State{Locked: locked, ScreenOff: off})
				if locked && !last.Locked {
					q.push(Event{Kind: KindLock, At: now, Detail: "CGSSessionScreenIsLocked"})
				}
				if off && !last.ScreenOff {
					q.push(Event{Kind: KindDisplayOff, At: now, Detail: "CGDisplayIsAsleep"})
				}
			}
		}
	}()
	return q.out, st, nil
}

// KeepDisplayOn keeps the display from turning off, and with it the session from being locked, when idle.
func KeepDisplayOn(on bool) error { return mac.KeepDisplayOn(on) }

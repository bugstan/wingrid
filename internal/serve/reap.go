package serve

// Reaping leftover instances (/reap).

import (
	"os"
	"slices"
	"time"

	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/state"
)

// idleThreshold is the default threshold for the "idle" mark in list and the tray and for reaping by idle time: state.IdleThreshold (30 minutes,
// the lower limit for reaping), or WINGRID_IDLE if that is longer. Both use the same value, so the instances marked idle are exactly those a default reap takes.
func idleThreshold() time.Duration {
	def := state.IdleThreshold * time.Millisecond
	if d, err := time.ParseDuration(os.Getenv("WINGRID_IDLE")); err == nil && d > def {
		return d
	}
	return def
}

// reapPlan selects the instances to reap by the rules of state.ReapSelect, after refreshing the activity.
func (s *server) reapPlan(r api.ReapReq) ([]state.ReapPick, error) {
	older, idle, err := state.ReapLimits(r.Older, r.Idle, idleThreshold())
	if err != nil {
		return nil, api.BadRequest("%v", err)
	}
	snap, err := s.snapshot()
	if err != nil {
		return nil, err
	}
	s.pollActivity(snap)
	st := s.store.Copy()
	var cands []state.ReapCand
	for _, in := range s.instancesView(snap, st, idle) {
		if in.Reg != nil && in.Reg.LeaseMode == "service" {
			continue
		}
		if s.isStarting(in.Port) {
			continue
		}
		if in.created == 0 || in.Reg != nil && in.Reg.Created != in.created {
			continue // unknown identity, or the process changed while sampling: leave it out of the plan
		}
		c := state.ReapCand{Port: in.Port, PID: in.PID, Created: in.created, StartedAt: in.StartedAt, IdleMS: in.IdleMS}
		// Unowned means orphan (the same rule as the orphan cleanup in loop, see isOrphan)
		c.Orphan = slices.Contains(in.Flags, "orphan")
		if in.Reg != nil {
			c.Registered, c.StartedAt = true, in.Reg.StartedAt
		}
		cands = append(cands, c)
	}
	return state.ReapSelect(cands, nowMS(), older.Milliseconds(), idle.Milliseconds()), nil
}

// isStarting reports whether the port is starting (see server.starting).
func (s *server) isStarting(port int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.starting[port]
}

func (s *server) reap(r api.ReapReq) (any, error) {
	picks, err := s.reapPlan(r)
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for _, p := range picks {
		m := map[string]any{"port": p.Port, "reason": p.Reason}
		if !r.Dry {
			if res, err := s.closeExpectedInstance(p.Port, 10*time.Second, "reap: "+p.Reason, &p); err != nil {
				m["error"] = err.Error()
			} else {
				m["closed"] = res.Closed
			}
		}
		out = append(out, m)
	}
	return map[string]any{"dry": r.Dry, "reaped": out}, nil
}

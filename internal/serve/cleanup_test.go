package serve

import (
	"testing"

	"github.com/bugstan/wingrid/internal/cdpproxy"
	"github.com/bugstan/wingrid/internal/state"
)

func TestCleanupDecision(t *testing.T) {
	now := int64(10_000_000)
	reg := state.Inst{PID: 1, Created: 2}
	page := state.Activity{PID: 1, Created: 2, CheckedAt: now, BlankSince: now - 600_000}
	activity := cdpproxy.ActivityView{LastRequestAt: now - 300_000}
	at, _ := cleanupDecision(state.CleanupConfig{}.Effective(), &reg, &page, false, activity, now)
	if at != now+1_500_000 {
		t.Fatalf("earliest cleanup time %d", at)
	}
	for _, tc := range []struct {
		name      string
		change    func(*state.Inst, *state.Activity, *cdpproxy.ActivityView)
		recording bool
		reason    string
	}{
		{"keep", func(r *state.Inst, p *state.Activity, a *cdpproxy.ActivityView) { r.Keep = true }, false, "kept until closed manually"},
		{"viewing", func(r *state.Inst, p *state.Activity, a *cdpproxy.ActivityView) { r.Peek = true }, false, "the user is viewing it"},
		{"request", func(r *state.Inst, p *state.Activity, a *cdpproxy.ActivityView) { a.Busy = true }, false, "request in progress"},
		{"sample expired", func(r *state.Inst, p *state.Activity, a *cdpproxy.ActivityView) { p.CheckedAt = 1 }, false, "waiting for a page sample"},
		{"not blank", func(r *state.Inst, p *state.Activity, a *cdpproxy.ActivityView) { p.BlankSince = 0 }, false, "the window is not a blank page"},
		{"recording", func(r *state.Inst, p *state.Activity, a *cdpproxy.ActivityView) {}, true, "recording in progress"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, p, a := reg, page, activity
			tc.change(&r, &p, &a)
			at, reason := cleanupDecision(state.CleanupConfig{}.Effective(), &r, &p, tc.recording, a, now)
			if at != 0 || reason != tc.reason {
				t.Fatalf("%d %s", at, reason)
			}
		})
	}
	page.BlankSince = 0
	if at, _ := cleanupDecision(state.CleanupConfig{Mode: "idle", Minutes: 60}, &reg, &page, false, activity, now); at != now+3_300_000 {
		t.Fatalf("idle mode %d", at)
	}
	reg.Keep = true
	if at, _ := cleanupDecision(state.CleanupConfig{Mode: "idle", Minutes: 60}, &reg, &page, false, activity, now); at != 0 {
		t.Fatal("a kept instance must not be scheduled for cleanup")
	}
}

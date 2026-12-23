package serve

// Yielding and reclaiming monitors (/yield, /reclaim).

import (
	"fmt"

	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/layout"
	"github.com/bugstan/wingrid/internal/state"
	"github.com/bugstan/wingrid/internal/winmgr"
)

// yieldRoute yields or reclaims a monitor (control API).
func (s *server) yieldRoute(b []byte, yield bool) (any, error) {
	var r api.MonitorReq
	if err := api.Decode(b, &r); err != nil {
		return nil, err
	}
	return s.setYield(r.Monitor, yield)
}

// setYield yields or reclaims a monitor (monitor may be left / center / right, a model name or DISPLAYn, see geom.ResolveMonitor).
// Yielding moves the instances on that monitor to free slots on other monitors; those that do not fit wait (one notification). A yielded monitor
// gets no new slots allocated. The record is kept persistently by monitor identity (state.Yielded, see layout.ApplyYield), so it still
// applies to the same monitor after docking or replugging renumbers DISPLAYn.
// The primary monitor is yielded by default: reclaim opens it to instances (recorded in state.PrimaryOpen by the identity of this primary monitor,
// persistent; void once another monitor becomes primary, see server.snapshot) and yield takes it back. When a development instance sets its
// slots with WINGRID_SLOTS, the primary monitor is not yielded by default and is recorded in state.Yielded like any other monitor
// (winmgr.PrimaryDefaultYield; for the bookkeeping see layout.ApplyYield).
func (s *server) setYield(monitor string, yield bool) (map[string]any, error) {
	snap, err := s.snapshot()
	if err != nil {
		return nil, err
	}
	m, err := resolveYieldMonitor(snap.Mons, monitor)
	if err != nil {
		return nil, err
	}
	dev := m.Device
	primaryDefault := winmgr.PrimaryDefaultYield()
	if err := yieldIdentityError(m, primaryDefault, yield); err != nil {
		return nil, err
	}
	_ = s.store.Update(func(st *state.State) bool {
		st.Yielded, st.PrimaryOpen = layout.ApplyYield(st.Yielded, st.PrimaryOpen, m, primaryDefault, yield)
		return true
	})
	snap, err = s.snapshot()
	if err != nil {
		return nil, err
	}
	yielded := append([]string{}, snap.Yielded...)
	verb := map[bool]string{true: "yield", false: "reclaim"}[yield]
	if m.Primary && primaryDefault && !yield {
		verb = "open the primary monitor"
	}
	s.logf("%s: %s; monitors without slot allocation: %v", verb, m.Label, yielded)
	out := map[string]any{"monitor": dev, "label": m.Label, "yielded": yielded}
	if !yield {
		s.retryEvacuations()
		if s.allocq != nil {
			s.allocq.poke()
		}
		return out, nil
	}
	s.layoutMu.Lock()
	defer s.layoutMu.Unlock()
	// Take a new snapshot under the lock: another path may have changed slots while we waited for it
	if snap, err = s.snapshot(); err != nil {
		return nil, err
	}
	moves, waiting := s.evacuateYielded(snap)
	if len(waiting) > 0 {
		s.notify(state.Notice{Title: i18n.T("Monitor yielded: instances waiting", "让出显示器：有实例在排队"), Text: fmt.Sprintf(i18n.T("After yielding %s, %d instance(s) have no free slot (ports %v). They stay in place for now and move automatically once a slot is free.", "让出 %s 后 %d 个实例没有空格子（端口 %v），先留在原处，有空格子时自动搬过去。"), m.Label, len(waiting), waiting)})
	}
	out["moved"], out["waiting"] = moves, waiting
	return out, nil
}

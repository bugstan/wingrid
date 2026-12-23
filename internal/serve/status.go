package serve

// State of the instances (/status, /events) and sampling of their pages.

import (
	"os"
	"sort"
	"strconv"
	"time"

	"github.com/bugstan/wingrid/internal/api"
	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/state"
	"github.com/bugstan/wingrid/internal/winmgr"
)

func (s *server) pidOf(port int) (uint32, error) {
	snap, err := s.snapshot()
	if err != nil {
		return 0, err
	}
	p := snap.InstanceByPort(port)
	if p == nil {
		return 0, api.Conflict(i18n.T("no running Chrome instance on port %d", "端口 %d 没有运行中的 Chrome 实例"), port)
	}
	return p.PID, nil
}

func (s *server) events(port int, since int64) (any, error) {
	registered := false
	s.store.View(func(st *state.State) { registered = st.Get(port) != nil })
	if !registered {
		return nil, api.Conflict(i18n.T("port %d is not registered", "端口 %d 没有登记"), port)
	}
	s.flushPending()
	var evs []state.Event
	registered = false
	s.store.View(func(st *state.State) {
		// The instance may have been cleaned up between the two reads, so check for nil again; the events are taken under the lock.
		if in := st.Get(port); in != nil {
			registered = true
			evs = state.EventsSince(in.Events, since)
		}
	})
	if !registered {
		return nil, api.Conflict(i18n.T("port %d is not registered", "端口 %d 没有登记"), port)
	}
	return NewEventsView(port, since, evs, s.startedAt, s.instanceDisplay(port), s.session()), nil
}

// liveProxy returns the proxy connection of the managed instance with this PID; ok is false without a record, with another PID or without a link (adopted instance).
func liveProxy(l *liveInst, pid uint32) (*proxyLink, bool) {
	if l == nil || l.pid != pid {
		return nil, false
	}
	return l.link, l.link != nil
}

// pollActivity checks the tabs of all instances (also unregistered ones) and updates the activity records.
func (s *server) pollActivity(snap *winmgr.Snapshot) int64 {
	store := s.store
	type res struct {
		port    int
		pid     uint32
		created int64
		pages   []state.Page
	}
	var rs []res
	for _, pid := range snap.InstancePIDs() {
		info, _ := snap.InstanceOf(pid)
		c, err := winmgr.ProcessCreated(pid)
		if err != nil {
			continue
		}
		s.mu.Lock()
		live := s.live[info.Port]
		s.mu.Unlock()
		// An adopted instance has no link (moveAndAdopt registers only the process), so there is no connection to query: skip it.
		pl, ok := liveProxy(live, pid)
		if !ok {
			continue
		}
		pages, err := pl.Pages()
		if err != nil {
			continue
		}
		rs = append(rs, res{info.Port, pid, c, pages})
	}
	now := nowMS()
	_ = store.Update(func(st *state.State) bool {
		if st.Activity == nil {
			st.Activity = map[string]*state.Activity{}
		}
		alive := map[string]bool{}
		for _, r := range rs {
			k := strconv.Itoa(r.port)
			alive[k] = true
			a := st.Activity[k]
			if a == nil || a.PID != r.pid || a.Created != r.created {
				a = &state.Activity{PID: r.pid, Created: r.created}
				st.Activity[k] = a
			}
			state.UpdateActivity(a, r.pages, now)
		}
		for k := range st.Activity {
			if p, _ := strconv.Atoi(k); !alive[k] && snap.InstanceByPort(p) == nil {
				delete(st.Activity, k)
			}
		}
		return true
	})
	return now
}

// winView converts a window to its view.
func winView(snap *winmgr.Snapshot, w winmgr.Window) WinView {
	j := WinView{HWND: winmgr.HwndStr(w.HWND), PID: w.PID, Title: w.Title, Class: w.Class, Rect: w.Frame,
		Monitor: snap.MonitorOf(w.Frame), Minimized: w.Iconic, Maximized: w.Zoomed}
	if p := snap.Procs[w.PID]; p != nil {
		j.Process = p.Exe
	}
	if info, ok := snap.InstanceOf(w.PID); ok {
		j.Port = info.Port
	}
	if !w.Iconic {
		j.Slot = geom.CurrentSlot(w.Frame, snap.AllSlots)
		for _, sl := range snap.AllSlots {
			if geom.Occupies(w.Frame, sl.Rect) {
				j.Slots = append(j.Slots, sl.No)
			}
		}
	}
	return j
}

// instancesView lists the instances by port, with registration, activity and flags for anything unusual.
func (s *server) instancesView(snap *winmgr.Snapshot, st *state.State, idle time.Duration) []InstView {
	out := []InstView{}
	for _, pid := range snap.InstancePIDs() {
		info, _ := snap.InstanceOf(pid)
		p := snap.Procs[pid]
		in := InstView{Port: info.Port, PID: pid, Mode: "pipe", UserDir: p.Args.UserDir, Listening: listening(info.Port), Windows: []WinView{}, Flags: []string{}}
		if c, err := winmgr.ProcessCreated(pid); err == nil {
			in.created = c
			in.StartedAt = state.FiletimeToUnixMS(c)
			if a := st.Activity[strconv.Itoa(info.Port)]; a != nil && a.PID == pid && a.Created == c {
				in.IdleMS, in.Pages, in.LastChange, in.PagesCheckedAt = state.IdleFor(a, nowMS()), a.Pages, a.LastChange, a.CheckedAt
			}
		}
		if r := st.Get(info.Port); r != nil && r.PID == pid {
			cp := *r
			cp.Events = nil
			in.Reg = &cp
		}
		for _, w := range snap.ChromeWindows(pid) {
			in.Windows = append(in.Windows, winView(snap, w))
		}
		add := func(f string) { in.Flags = append(in.Flags, f) }
		if in.Reg == nil {
			add("unregistered")
		} else if in.Reg.Hold {
			add("hold")
		}
		s.mu.Lock()
		l := s.live[info.Port]
		leaseID := ""
		if l != nil && l.pid == pid {
			leaseID = l.leaseID
		}
		s.mu.Unlock()
		if leaseID != "" {
			if v, ok := s.leases.View(leaseID); ok {
				in.Lease = &v
			}
		}
		in.CleanupReason = i18n.T("not managed by this serve", "不由当前服务管理")
		if l != nil && l.pid == pid && l.created == in.created {
			if link := l.link; link != nil {
				in.Linked = true
				a := link.p.Activity()
				in.LastRequestAt = a.LastRequestAt
				if in.Reg != nil {
					in.Keep = in.Reg.Keep
				}
				in.CleanupAt, in.CleanupReason = cleanupDecision(st.Cleanup, in.Reg, st.Activity[strconv.Itoa(in.Port)], recordingInstance(st, in.Reg), a, nowMS())
			}
		}
		if s.isOrphan(info.Port, pid, info.Pipe) {
			add("orphan")
		}
		if !in.Listening {
			add("not-listening")
		}
		if in.IdleMS >= idle.Milliseconds() {
			add("idle")
		}
		if len(in.Windows) == 0 {
			add("no-window")
		} else {
			switch w := in.Windows[0]; {
			case w.Minimized:
				add("minimized")
			case w.Maximized:
				add("maximized")
			case w.Slot == 0:
				add("outside-slots")
			}
		}
		out = append(out, in)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Port < out[j].Port })
	return out
}

func (s *server) status() (*StatusView, error) {
	snap, err := s.snapshot()
	if err != nil {
		return nil, err
	}
	st := s.store.Copy()
	s.mu.Lock()
	notices := append([]string(nil), s.notices...)
	s.mu.Unlock()
	queue := s.allocq.view(time.Now())
	return &StatusView{SlotWait: SlotWaiters(queue, time.Now()),
		Cleanup: st.Cleanup, Slots: snap.SlotStatuses(), Instances: s.instancesView(snap, st, idleThreshold()), Locks: st.Locks,
		Monitors: s.allocMonitors(snap), Queue: queue, Yielded: snap.Yielded, Evacuating: st.Evacuating, LastVersion: st.LastVersion, Notes: snap.Notes, Notices: notices,
		Serve:   &ServeView{PID: uint32(os.Getpid()), StartedAt: s.startedAt, Build: s.build, Chain: winmgr.ProcChain(uint32(os.Getpid()))},
		Session: s.session(),
	}, nil
}

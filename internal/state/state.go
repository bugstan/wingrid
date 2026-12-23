// Package state holds the state of the instances (in the memory of serve; only the cleanup settings, yielded monitors,
// open primary monitors and last Chrome version are written atomically to %LOCALAPPDATA%\wingrid\state.json) and pure
// logic: checking registrations, the ring buffer of window events, locks and queues, idle statistics, choosing what to
// reap, and slot assignment when restoring all windows. See store.go for holding and saving the state.
package state

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
)

const (
	MaxEvents  = 200 // window events kept per instance (ring buffer)
	CoalesceMS = 300 // events of the same kind no further apart than this are merged (continuous position changes while dragging)
)

// Event is a window event (times are Unix milliseconds of the Windows clock).
type Event struct {
	T     int64      `json:"t"`
	Until int64      `json:"until,omitempty"` // time of the last merged event
	Kind  string     `json:"kind"`            // move / resize / minimize / unminimize / maximize / movesize-start / movesize-end / restore / place / display (settings of its monitor changed)
	Rect  *geom.Rect `json:"rect,omitempty"`
	// Detail is a readable description (for display events the change, such as "DISPLAY9 refresh rate 120 → 60 Hz")
	Detail string `json:"detail,omitempty"`
}

func (e Event) last() int64 { return max(e.T, e.Until) }

// Inst is the registration of an instance.
type Inst struct {
	Port        int        `json:"port"`
	PID         uint32     `json:"pid"`
	Created     int64      `json:"created"` // process creation time (FILETIME, 100 ns), checked together with the PID against PID reuse
	HWND        string     `json:"hwnd,omitempty"`
	Slot        int        `json:"slot"`
	Placed      *geom.Rect `json:"placed,omitempty"` // visible frame read back after the last placement (the reference for being in place when placement is inexact, to avoid restoring again and again)
	Owner       string     `json:"owner"`
	Label       string     `json:"label,omitempty"` // name given by acquire --owner (used as the window name; the port is used without it)
	StartedAt   int64      `json:"startedAt"`       // Unix milliseconds
	Keep        bool       `json:"keep,omitempty"`  // kept until closed by hand, excluded from automatic cleanup
	Hold        bool       `json:"hold"`
	Peek        bool       `json:"peek,omitempty"`        // brought to the foreground for viewing from the tray (Hold is also true then)
	Mode        string     `json:"mode,omitempty"`        // CDP channel: pipe (through the proxy)
	LeaseMode   string     `json:"leaseMode,omitempty"`   // empty for old callers; service is reaped only through its task lease shared by both ends
	IdleCleanup bool       `json:"idleCleanup,omitempty"` // the tray's blank / idle policy may close a service lease early; the exit receipt must still be confirmed
	Version     string     `json:"version,omitempty"`     // Chrome version of this instance (Browser in /json/version)
	Events      []Event    `json:"events,omitempty"`
	// CDP counts what the proxy rewrote / blocked / injected for this instance (key is action:method)
	CDP map[string]int `json:"cdp,omitempty"`
}

func (in *Inst) AutoCleanupEligible() bool {
	return in != nil && (in.LeaseMode != "service" || in.IdleCleanup)
}

// State is the state held by serve. Only Cleanup, Yielded, PrimaryOpen and LastVersion are saved (see persisted in
// store.go); registrations (with window events and CDP counts), locks, page activity and ports waiting to be moved live
// only in memory and start empty after serve restarts.
type State struct {
	Cleanup   CleanupConfig         `json:"cleanup"`
	Instances map[string]*Inst      `json:"instances"`
	Locks     map[string]*LockState `json:"locks,omitempty"`
	// LastVersion is the last Chrome version seen; when the current one differs, a new check of measurements is suggested
	LastVersion string `json:"lastVersion,omitempty"`
	// Activity is the tab usage of the instance on each port (including unregistered ones), updated by serve every 30 seconds
	Activity map[string]*Activity `json:"activity,omitempty"`
	// Yielded lists the yielded monitors (no slots are allocated there until reclaimed) by monitor identity
	// (geom.Monitor.PrimaryKey, see layout.ApplyYield), so the same monitor is recognized after docking or replugging
	// renumbers DISPLAYn. Evacuating lists the ports waiting for a free slot to move to after a yield or a monitor
	// change
	Yielded    []string `json:"yielded,omitempty"`
	Evacuating []int    `json:"evacuating,omitempty"`
	// PrimaryOpen lists primary monitors opened to instances by reclaim (geom.Monitor.PrimaryKey: device name plus the
	// identity of the monitor). The primary monitor is yielded by default: one not listed here gets no slots, and yield
	// takes it back. The record becomes invalid once another monitor is primary, even if the old one becomes primary
	// again
	PrimaryOpen []string `json:"primaryOpen,omitempty"`
}

// Notice is a tray notification waiting to be shown.
type Notice struct {
	At    int64  `json:"at"`
	Title string `json:"title"`
	Text  string `json:"text"`
}

func NewState() *State {
	return &State{Cleanup: CleanupConfig{}.Effective(), Instances: map[string]*Inst{}, Locks: map[string]*LockState{}}
}

// Locks: one global lock for frame-by-frame recording (rec, capacity reserved by number of recordings); other names are
// exclusive locks defined by callers.
const WaiterStaleMS = 5000 // a waiter not refreshed for longer than this (its waiting process has ended) is removed from the queue

// Holder is a holder of a lock or a waiter for it.
type Holder struct {
	Port    int    `json:"port"`
	PID     uint32 `json:"pid"`     // main Chrome process of the holding instance
	Created int64  `json:"created"` // checked together with the PID; the lock is released when the instance exits
	Owner   string `json:"owner"`
	Units   int    `json:"units,omitempty"` // number of recordings reserved at once; 0 is exclusive
	At      int64  `json:"at"`              // when the lock was taken or waiting started (Unix milliseconds)
	Seen    int64  `json:"seen,omitempty"`  // last refresh by the waiter
}

// LockState holds the holders and the queue of a lock.
type LockState struct {
	Holders []Holder `json:"holders,omitempty"`
	Queue   []Holder `json:"queue,omitempty"`
}

// LockName validates a lock name: rec is the recording lock (capacity reserved by number of recordings), other names
// are mutexes defined by callers. Only lowercase letters, digits, dots, underscores and hyphens, starting with a letter
// or digit, at most 64 characters.
func LockName(s string) (string, error) {
	if !lockNameRe.MatchString(s) {
		return "", fmt.Errorf(i18n.T("invalid lock name %q: use only lowercase letters, digits, dots, underscores and hyphens, starting with a letter or digit, at most 64 characters", "锁名 %q 不合法：只能用小写字母、数字、点、下划线、连字符，以字母或数字开头，最长 64"), s)
	}
	return s, nil
}

var lockNameRe = regexp.MustCompile("^[a-z0-9][a-z0-9._-]{0,63}$")

// ShownLocks returns the lock names shown in the tray and by list: rec always comes first, other locks only when they
// have a holder or a waiter (sorted by name).
func ShownLocks(locks map[string]*LockState) []string {
	var other []string
	for name, ls := range locks {
		if name != "rec" && ls != nil && (len(ls.Holders) > 0 || len(ls.Queue) > 0) {
			other = append(other, name)
		}
	}
	sort.Strings(other)
	return append([]string{"rec"}, other...)
}

// first returns the first holder (nil when there is none).
func (ls *LockState) first() *Holder {
	if len(ls.Holders) == 0 {
		return nil
	}
	return &ls.Holders[0]
}

// AcquireUnits reserves capacity atomically; small requests cannot overtake a large one at the head of the queue. The
// caller must have validated the capacity.
func (s *State) AcquireUnits(name string, h Holder, now int64, capacity int) (bool, *Holder, int) {
	if s.Locks == nil {
		s.Locks = map[string]*LockState{}
	}
	ls := s.Locks[name]
	if ls == nil {
		ls = &LockState{}
		s.Locks[name] = ls
	}
	// Drop stale waiters (the caller's own entry stays) and find the caller's position
	live, idx := ls.Queue[:0:0], -1
	for _, w := range ls.Queue {
		switch {
		case w.Port == h.Port:
			idx = len(live)
			live = append(live, w)
		case now-w.Seen <= WaiterStaleMS:
			live = append(live, w)
		}
	}
	without := func() []Holder {
		if idx < 0 {
			return live
		}
		return append(live[:idx:idx], live[idx+1:]...)
	}
	used := 0
	for _, held := range ls.Holders {
		if held.Port == h.Port && held.PID == h.PID && held.Created == h.Created {
			ls.Queue = without()
			return held.Units == h.Units, &held, 0
		}
		if held.Units == 0 {
			used += capacity
		} else {
			used += held.Units
		}
	}
	units := h.Units
	if units == 0 {
		units = capacity
	}
	if units > 0 && units <= capacity-used && (idx == 0 || (idx < 0 && len(live) == 0)) {
		h.At, h.Seen = now, 0
		ls.Holders = append(ls.Holders, h)
		ls.Queue = without()
		return true, &h, 0
	}
	if idx < 0 {
		h.At, h.Seen = now, now
		live = append(live, h)
		idx = len(live) - 1
	} else {
		live[idx].Seen = now
	}
	ls.Queue = live
	return false, ls.first(), idx + 1
}

// LeaveQueue removes the port from the queue of a lock (when waiting timed out).
func (s *State) LeaveQueue(name string, port int) {
	if ls := s.Locks[name]; ls != nil {
		q := ls.Queue[:0:0]
		for _, w := range ls.Queue {
			if w.Port != port {
				q = append(q, w)
			}
		}
		ls.Queue = q
	}
}

// Release releases a lock. The holder is matched by port, PID and creation time, so that a port reused by a new
// instance does not release someone else's lock. It returns the number of recordings that were held, or an error when
// this instance is not a holder (also when nobody holds the lock).
func (s *State) Release(name string, port int, pid uint32, created int64) (int, error) {
	if ls := s.Locks[name]; ls != nil {
		for i, h := range ls.Holders {
			if h.Port == port && h.PID == pid && h.Created == created {
				ls.Holders = append(ls.Holders[:i:i], ls.Holders[i+1:]...)
				return h.Units, nil
			}
		}
	}
	return 0, fmt.Errorf(i18n.T("%s is not held by this instance on port %d", "%s 不由端口 %d 的这个实例持有"), name, port)
}

// DropInstance releases all locks held by the instance (port, PID and creation time) and removes it from all queues
// (when its lease starts closing); it reports whether anything changed.
func (s *State) DropInstance(port int, pid uint32, created int64) bool {
	changed := false
	for _, ls := range s.Locks {
		held := ls.Holders[:0:0]
		for _, h := range ls.Holders {
			if h.Port == port && h.PID == pid && h.Created == created {
				changed = true
				continue
			}
			held = append(held, h)
		}
		ls.Holders = held
		q := ls.Queue[:0:0]
		for _, w := range ls.Queue {
			if w.Port == port {
				changed = true
				continue
			}
			q = append(q, w)
		}
		ls.Queue = q
	}
	return changed
}

// pruneLocks releases locks whose holding instance has exited, removes exited instances from the queues and deletes empty locks.
func (s *State) pruneLocks(alive func(pid uint32, created int64) bool) bool {
	changed := false
	for name, ls := range s.Locks {
		var kept []Holder
		for _, h := range ls.Holders {
			if alive(h.PID, h.Created) {
				kept = append(kept, h)
			} else {
				changed = true
			}
		}
		ls.Holders = kept
		q := ls.Queue[:0:0]
		for _, w := range ls.Queue {
			if alive(w.PID, w.Created) {
				q = append(q, w)
			} else {
				changed = true
			}
		}
		ls.Queue = q
		if len(ls.Holders) == 0 && len(ls.Queue) == 0 {
			delete(s.Locks, name)
		}
	}
	return changed
}

func (s *State) Get(port int) *Inst {
	if s.Instances == nil {
		return nil
	}
	return s.Instances[strconv.Itoa(port)]
}

func (s *State) Put(in *Inst) {
	if s.Instances == nil {
		s.Instances = map[string]*Inst{}
	}
	s.Instances[strconv.Itoa(in.Port)] = in
}

func (s *State) Delete(port int) { delete(s.Instances, strconv.Itoa(port)) }

// Sorted returns all registrations sorted by port.
func (s *State) Sorted() []*Inst {
	out := make([]*Inst, 0, len(s.Instances))
	for _, in := range s.Instances {
		out = append(out, in)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Port < out[j].Port })
	return out
}

// Prune checks the PID and creation time of all registrations and removes those whose process is gone, with the locks
// they held or waited for; it returns the removed ports and whether anything changed.
func (s *State) Prune(alive func(pid uint32, created int64) bool) ([]int, bool) {
	var gone []int
	for _, in := range s.Sorted() {
		if !alive(in.PID, in.Created) {
			s.Delete(in.Port)
			gone = append(gone, in.Port)
		}
	}
	changed := s.pruneLocks(alive)
	return gone, changed || len(gone) > 0
}

// AddEvent appends an event: it is merged into the previous one when that is of the same kind and no more than
// CoalesceMS earlier; beyond MaxEvents the oldest are dropped.
func (in *Inst) AddEvent(e Event) {
	if n := len(in.Events); n > 0 {
		l := &in.Events[n-1]
		if l.Kind == e.Kind && e.T-l.last() <= CoalesceMS && e.T >= l.T {
			l.Until = e.T
			if e.Rect != nil {
				l.Rect = e.Rect
			}
			return
		}
	}
	in.Events = append(in.Events, e)
	if len(in.Events) > MaxEvents {
		in.Events = append([]Event(nil), in.Events[len(in.Events)-MaxEvents:]...)
	}
}

// EventsSince returns the events that happened at or after since, or were still going on then.
func EventsSince(evs []Event, since int64) []Event {
	out := []Event{}
	for _, e := range evs {
		if e.last() >= since {
			out = append(out, e)
		}
	}
	return out
}

// Idle detection: serve queries /json/list of every instance (including unregistered ones) every ActivityPollMS. An
// instance is idle when all its tabs have been about:blank or a new tab page for IdleThreshold; a changing tab URL or
// title counts as use.
const (
	ActivityPollMS = 30_000
	// IdleThreshold marks instances as idle in list and the tray and is the default idle threshold of reap: 30 minutes,
	// the same as the lower limit ReapMinIdle, so that the instances marked idle are exactly those a default reap
	// closes. The environment variable WINGRID_IDLE can only raise it (see idleThreshold in internal/serve).
	IdleThreshold = 30 * 60_000
)

// Page is a tab in /json/list.
type Page struct {
	Type  string `json:"type"`
	URL   string `json:"url"`
	Title string `json:"title"`
}

// Activity records the usage of an instance (by port, reset when the PID or creation time changes).
type Activity struct {
	PID        uint32 `json:"pid"`
	Created    int64  `json:"created"`
	CheckedAt  int64  `json:"checkedAt"`
	BlankSince int64  `json:"blankSince,omitempty"` // since when all tabs have been blank pages; 0 when not blank
	LastChange int64  `json:"lastChange"`           // last change of a tab URL or title
	Sig        string `json:"sig"`
	Pages      int    `json:"pages"`
}

// BlankURL reports whether u is a blank page: about:blank, a new tab page, or the initial page of an app window
// (chromeproc.AppURL, "data:text/html,").
func BlankURL(u string) bool {
	return u == "" || u == "about:blank" || u == "data:text/html," || strings.HasPrefix(u, "chrome://newtab") || strings.HasPrefix(u, "chrome://new-tab-page") ||
		strings.HasPrefix(u, "chrome-search://local-ntp")
}

// UpdateActivity updates the record with a result of /json/list.
func UpdateActivity(a *Activity, pages []Page, now int64) {
	var sig []string
	blank := true
	n := 0
	for _, p := range pages {
		if p.Type != "page" {
			continue
		}
		n++
		sig = append(sig, p.URL+"\x00"+p.Title)
		if !BlankURL(p.URL) {
			blank = false
		}
	}
	sort.Strings(sig)
	j := strings.Join(sig, "\n")
	if a.CheckedAt == 0 || j != a.Sig {
		a.LastChange = now
	}
	a.Sig, a.Pages, a.CheckedAt = j, n, now
	switch {
	case !blank:
		a.BlankSince = 0
	case a.BlankSince == 0:
		a.BlankSince = now
	}
}

// IdleFor returns for how many milliseconds the instance has been idle (0 when not blank).
func IdleFor(a *Activity, now int64) int64 {
	if a == nil || a.BlankSince == 0 {
		return 0
	}
	return now - a.BlankSince
}

// ReapCand is a candidate instance for reaping.
type ReapCand struct {
	PID        uint32
	Created    int64
	Port       int
	Registered bool
	StartedAt  int64 // registered start time (process start time when unregistered)
	IdleMS     int64 // milliseconds idle so far
	Orphan     bool  // confirmed orphan: its pipe is broken (started before serve restarted), so nobody can control it any more
}

// Lower limits of the /reap thresholds: an instance whose owner may still be there is reaped only when it was started
// more than 2 hours ago or has been idle for 30 minutes. Smaller thresholds are rejected, so that calling the API
// directly with a tiny older / idle cannot close instances in use; 0 turns a condition off. Confirmed orphans (Orphan)
// ignore the thresholds and are reaped at any time.
const (
	ReapMinOlder = 2 * time.Hour
	ReapMinIdle  = 30 * time.Minute
)

// ReapLimits parses older / idle of /reap (Go durations). When empty, older is 2h and idle the larger of defIdle and
// the lower limit; 0 turns the condition off; negative values and values above 0 but below the limit are errors (see
// ReapThresholdText).
func ReapLimits(older, idle string, defIdle time.Duration) (time.Duration, time.Duration, error) {
	o, i := ReapMinOlder, max(defIdle, ReapMinIdle)
	parse := func(name, v string, out *time.Duration) error {
		if v == "" {
			return nil
		}
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf(i18n.T("%s is not a valid duration (such as 2h, 30m, 0): %s", "%s 不是合法时长（如 2h、30m、0）：%s"), name, v)
		}
		*out = d
		return nil
	}
	if err := parse("older", older, &o); err != nil {
		return 0, 0, err
	}
	if err := parse("idle", idle, &i); err != nil {
		return 0, 0, err
	}
	if o < 0 || o > 0 && o < ReapMinOlder || i < 0 || i > 0 && i < ReapMinIdle {
		return 0, 0, errors.New(ReapThresholdText(older, idle))
	}
	return o, i, nil
}

// ReapThresholdText is the error message for invalid thresholds.
func ReapThresholdText(older, idle string) string {
	return fmt.Sprintf(i18n.T("older must be 0 (ignore age) or at least 2h, and idle must be 0 (ignore idle time) or at least 30m (got older=%s, idle=%s); orphan instances with a broken pipe are always reaped",
		"older 须为 0（不按时长）或不小于 2h，idle 须为 0（不按空闲）或不小于 30m（收到 older=%s、idle=%s）；管道已断的无主实例总会回收"), orDefault(older), orDefault(idle))
}

func orDefault(v string) string {
	if v == "" {
		return i18n.T("default", "缺省")
	}
	return v
}

// ReapPick is an instance to reap and the reason.
type ReapPick struct {
	Port    int    `json:"port"`
	Reason  string `json:"reason"`
	PID     uint32 `json:"pid"`
	Created int64  `json:"created"`
}

// Matches checks the original candidate before reaping, so that a new instance is not closed when the port or PID was reused.
func (p ReapPick) Matches(pid uint32, created int64) bool {
	return p.PID == pid && p.Created == created
}

// ReapSelect picks the instances to reap: confirmed orphans at any time; those idle for at least idleMS (registered or
// not); registered ones started more than olderMS ago. The caller enforces the lower limits with ReapLimits.
func ReapSelect(cands []ReapCand, now, olderMS, idleMS int64) []ReapPick {
	var out []ReapPick
	for _, c := range cands {
		var why string
		switch {
		case c.Orphan:
			why = i18n.T("pipe broken (orphan)", "管道已断（无主）")
		case idleMS > 0 && c.IdleMS >= idleMS:
			why = fmt.Sprintf(i18n.T("idle %s", "空闲 %s"), DurText(c.IdleMS))
		case c.Registered && olderMS > 0 && now-c.StartedAt > olderMS:
			why = fmt.Sprintf(i18n.T("started more than %d minutes ago", "启动超过 %d 分钟"), olderMS/60_000)
		}
		if why != "" {
			out = append(out, ReapPick{Port: c.Port, Reason: why, PID: c.PID, Created: c.Created})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Port < out[j].Port })
	return out
}

// AssignAll assigns slots when restoring all windows: cur[i] is the current slot of instance i (0 when it is in no slot
// or minimized), othersUsed holds the slots occupied by other windows. An instance keeps its slot when no other window
// occupies it and no earlier instance has it; the rest get the free slots in order of number, or 0 when none is left.
func AssignAll(cur []int, othersUsed map[int]bool, slots []geom.Slot) []int {
	out := make([]int, len(cur))
	taken := map[int]bool{}
	for i, c := range cur {
		if c != 0 && !othersUsed[c] && !taken[c] {
			out[i] = c
			taken[c] = true
		}
	}
	for i := range cur {
		if out[i] != 0 {
			continue
		}
		for _, s := range slots {
			if !othersUsed[s.No] && !taken[s.No] {
				out[i] = s.No
				taken[s.No] = true
				break
			}
		}
	}
	return out
}

// FiletimeToUnixMS converts a Windows FILETIME (100 ns since 1601) to Unix milliseconds.
func FiletimeToUnixMS(ft int64) int64 { return (ft - 116444736000000000) / 10000 }

// DurText writes milliseconds as "N min", or "N s" below one minute.
func DurText(ms int64) string {
	if ms < 60_000 {
		return fmt.Sprintf(i18n.T("%d s", "%d 秒"), ms/1000)
	}
	return fmt.Sprintf(i18n.T("%d min", "%d 分钟"), ms/60_000)
}

// WindowMoved reports whether the events show that the window was touched (moved, resized, minimized, maximized,
// restored and so on). Proxy records (cdp:) and focus records (focus:) do not count, but session lock / screen off
// (lock, screen-off) do.
func WindowMoved(evs []Event) bool {
	for _, e := range evs {
		if !strings.HasPrefix(e.Kind, "cdp:") && !strings.HasPrefix(e.Kind, "focus:") {
			return true
		}
	}
	return false
}

package serve

// Allocation queue for instances (platform-independent). Requests wait in arrival order (FIFO). A group request (the N requests with
// the same group name, whoever the callers are) is allocated as a whole on one monitor once all members have arrived.
// Each round serve samples the monitors and free slots and calls internal/alloc to plan (including anti-starvation reservations);
// this file only does queueing, grouping, granting, leaving and error reporting.
// Slots and ports that are allocated but whose instance is not registered yet are pending: slot picking and later plans treat them as occupied.

import (
	"fmt"
	"sync"
	"time"

	"github.com/bugstan/wingrid/internal/alloc"
	"github.com/bugstan/wingrid/internal/geom"
	"github.com/bugstan/wingrid/internal/i18n"
	"github.com/bugstan/wingrid/internal/instance"
	"github.com/bugstan/wingrid/internal/state"
)

// How long a group name stays marked: after a group was allocated or failed, late members with the same name get an error instead of
// starting a new group (the name cannot be reused for 10 minutes; callers generate the random part).
const allocTombKeep = 10 * time.Minute

// allocImpossibleGrace: a waiting request that monitor changes made impossible fails only after this long (monitors can disappear briefly while settings are being changed).
const allocImpossibleGrace = 5 * time.Second

type allocEntry struct {
	id      uint64
	key     string // group key (the group name); empty for a single request
	group   string // group name (for display)
	need    alloc.Need
	members []*allocMember
	since   time.Time
	reason  string
	target  string    // monitor whose slots the previous round reserved against starvation (kept on a tie, see alloc.Schedule)
	checked bool      // feasibility was checked once (a request that fails the first check is rejected at once)
	badAt   time.Time // when a waiting request was first found to be impossible
}

type allocMember struct {
	owner string
	entry *allocEntry
	done  chan struct{}
	slot  geom.Slot
	port  int
	err   error
}

type allocTomb struct {
	err error
	at  time.Time
}

type allocQueue struct {
	mu      sync.Mutex
	seq     uint64
	entries []*allocEntry
	groups  map[string]*allocEntry
	tombs   map[string]allocTomb
	pending map[int]int // allocated slot (instance not registered yet) -> port
	kick    chan struct{}
}

func newAllocQueue() *allocQueue {
	return &allocQueue{groups: map[string]*allocEntry{}, tombs: map[string]allocTomb{}, pending: map[int]int{}, kick: make(chan struct{}, 1)}
}

func (q *allocQueue) poke() {
	select {
	case q.kick <- struct{}{}:
	default:
	}
}

// validNeed checks the request parameters: group size 0 to MaxPorts (the limit of the port range; the slots of one monitor limit it further),
// at least 1 with a group name; without a group name only a single instance is allowed.
func validNeed(group string, size int, minHz float64) (alloc.Need, error) {
	if minHz < 0 || minHz > 1000 {
		return alloc.Need{}, fmt.Errorf(i18n.T("minimum refresh rate %v is out of range (0 to 1000)", "最低刷新率 %v 超出范围（0～1000）"), minHz)
	}
	if len(group) > groupNameMaxBytes {
		return alloc.Need{}, fmt.Errorf(i18n.T("group name is too long (at most %d bytes)", "组名过长（最多 %d 字节）"), groupNameMaxBytes)
	}
	if size < 0 || size > instance.MaxPorts {
		return alloc.Need{}, fmt.Errorf(i18n.T("group size %d is out of range (0 to %d)", "组大小 %d 超出范围（0～%d）"), size, instance.MaxPorts)
	}
	if group == "" {
		if size > 1 {
			return alloc.Need{}, fmt.Errorf(i18n.T("group size %d requires a group name", "组大小 %d 需要同时给出组名"), size)
		}
		return alloc.Need{N: 1, MinHz: minHz}, nil
	}
	if size < 1 || size > instance.MaxPorts {
		return alloc.Need{}, fmt.Errorf(i18n.T("group size must be 1 to %d", "组大小须为 1～%d"), instance.MaxPorts)
	}
	return alloc.Need{N: size, MinHz: minHz}, nil
}

// join registers a request; an empty group means a single request. Group names share one global namespace (local requests and service leases).
func (q *allocQueue) join(group, owner string, need alloc.Need, now time.Time) (*allocMember, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.pruneLocked(now)
	m := &allocMember{owner: owner, done: make(chan struct{})}
	if group == "" {
		q.seq++
		e := &allocEntry{id: q.seq, need: need, since: now, members: []*allocMember{m}}
		m.entry = e
		q.entries = append(q.entries, e)
		q.poke()
		return m, nil
	}
	key := group
	if t, ok := q.tombs[key]; ok {
		return nil, t.err
	}
	e := q.groups[key]
	if e == nil {
		q.seq++
		e = &allocEntry{id: q.seq, key: key, group: group, need: need, since: now}
		q.groups[key] = e
		q.entries = append(q.entries, e)
	} else if e.need != need {
		return nil, fmt.Errorf(i18n.T("members of group %s disagree: the first member requires %s, this one %s", "组 %s 的成员参数不一致：先到成员要求 %s，本次 %s"), group, e.need.Desc(), need.Desc())
	}
	if len(e.members) >= e.need.N {
		return nil, fmt.Errorf(i18n.T("group %s already has %d members", "组 %s 已有 %d 个成员"), group, e.need.N)
	}
	m.entry = e
	e.members = append(e.members, m)
	q.poke()
	return m, nil
}

// leave is called when a member stops waiting (canceled, timed out). If it was already allocated it returns true and the caller releases
// the pending entry; otherwise the member leaves the queue and the rest of its group fails too (a group cannot be allocated with a member missing).
func (q *allocQueue) leave(m *allocMember, cause error, now time.Time) (granted bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	select {
	case <-m.done:
		return m.err == nil
	default:
	}
	e := m.entry
	m.err = cause
	close(m.done)
	others := 0
	for _, x := range e.members {
		if x != m {
			others++
		}
	}
	err := cause
	if e.key != "" {
		err = fmt.Errorf(i18n.T("group member %s withdrew its request (%v); group %s will not be allocated", "同组成员 %s 已退出申请（%v），组 %s 不再分配"), m.owner, cause, e.group)
	}
	q.failLocked(e, err, now)
	return false
}

// failLocked fails a whole request: unfinished members get err, and the group name gets a tombstone.
func (q *allocQueue) failLocked(e *allocEntry, err error, now time.Time) {
	for _, x := range e.members {
		select {
		case <-x.done:
		default:
			x.err = err
			close(x.done)
		}
	}
	q.removeLocked(e)
	if e.key != "" {
		q.tombs[e.key] = allocTomb{err: err, at: now}
	}
}

func (q *allocQueue) removeLocked(e *allocEntry) {
	out := q.entries[:0]
	for _, x := range q.entries {
		if x != e {
			out = append(out, x)
		}
	}
	q.entries = out
	if e.key != "" && q.groups[e.key] == e {
		delete(q.groups, e.key)
	}
}

// grantLocked hands out slots and ports in the members' arrival order and registers them as pending.
func (q *allocQueue) grantLocked(e *allocEntry, slots []geom.Slot, ports []int, now time.Time) {
	for i, m := range e.members {
		m.slot, m.port = slots[i], ports[i]
		q.pending[slots[i].No] = ports[i]
		close(m.done)
	}
	q.removeLocked(e)
	if e.key != "" {
		q.tombs[e.key] = allocTomb{err: fmt.Errorf(i18n.T("group %s was already allocated its %d instances; a group name cannot be reused", "组 %s 已分配完 %d 个实例，组名不能重复使用"), e.group, e.need.N), at: now}
	}
}

// reserve registers a fixed slot directly (no queue); it succeeds only if the slot is not allocated and one of the candidate ports is unallocated.
func (q *allocQueue) reserve(slot int, ports []int) (int, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, taken := q.pending[slot]; taken {
		return 0, false
	}
	busy := map[int]bool{}
	for _, p := range q.pending {
		busy[p] = true
	}
	for _, p := range ports {
		if !busy[p] {
			q.pending[slot] = p
			return p, true
		}
	}
	return 0, false
}

// release drops the pending entry of an allocated slot (after the instance was registered or failed to start).
func (q *allocQueue) release(slot int) {
	q.mu.Lock()
	delete(q.pending, slot)
	q.mu.Unlock()
	q.poke()
}

// pendingSlots returns the allocated slots whose instance is not registered yet -> port.
func (q *allocQueue) pendingSlots() map[int]int {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make(map[int]int, len(q.pending))
	for k, v := range q.pending {
		out[k] = v
	}
	return out
}

// pendingReserved turns pending (slot -> port) into hard-occupied slots for move planning (reserved of layout.PlanEvacuation / Relayout):
// no other instance may be moved into a slot that was allocated to a waiting request but is not registered yet, or the new instance
// would be placed in the same slot and two instance windows would overlap.
// If the instance is already registered in this slot with this port (the short overlap between registration and releasing pending),
// the entry is the instance itself and does not count.
func pendingReserved(pending map[int]int, instSlots map[int]int) map[int]bool {
	out := map[int]bool{}
	for slot, port := range pending {
		if instSlots[port] != slot {
			out[slot] = true
		}
	}
	return out
}

// takenLocked reports whether a slot or port is already pending (taken by a fixed-slot request during planning).
func (q *allocQueue) takenLocked(slots []geom.Slot, ports []int) bool {
	for _, sl := range slots {
		if _, ok := q.pending[sl.No]; ok {
			return true
		}
	}
	for _, p := range ports {
		for _, x := range q.pending {
			if x == p {
				return true
			}
		}
	}
	return false
}

func (q *allocQueue) pruneLocked(now time.Time) {
	for k, t := range q.tombs {
		if now.Sub(t.at) > allocTombKeep {
			delete(q.tombs, k)
		}
	}
}

func (q *allocQueue) empty() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.entries) == 0
}

// step runs one planning round: check tells whether a request can be met (empty string: yes), schedule returns this round's grants, ports are the free ports (used in order).
func (q *allocQueue) step(now time.Time, check func(alloc.Need) string, schedule func([]alloc.Req) alloc.Plan, ports []int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.pruneLocked(now)
	for _, e := range append([]*allocEntry(nil), q.entries...) {
		msg := check(e.need)
		switch {
		case msg == "":
			e.badAt = time.Time{}
		case !e.checked:
			q.failLocked(e, fmt.Errorf("%s", msg), now)
			continue
		case e.badAt.IsZero():
			e.badAt = now
		case now.Sub(e.badAt) >= allocImpossibleGrace:
			q.failLocked(e, fmt.Errorf(i18n.T("monitors changed while waiting and the request can no longer be met: %s", "排队期间显示器变化，申请已无法满足：%s"), msg), now)
			continue
		}
		e.checked = true
	}
	var reqs []alloc.Req
	for _, e := range q.entries {
		reqs = append(reqs, alloc.Req{ID: e.id, Need: e.need, Ready: len(e.members) == e.need.N, Target: e.target})
	}
	if len(reqs) == 0 {
		return
	}
	plan := schedule(reqs)
	for _, e := range append([]*allocEntry(nil), q.entries...) {
		got, ok := plan.Grants[e.id]
		if !ok {
			e.reason, e.target = plan.Waiting[e.id], plan.Targets[e.id]
			continue
		}
		if len(got) != e.need.N || len(ports) < e.need.N || q.takenLocked(got, ports[:e.need.N]) {
			e.reason = i18n.T("a slot or port was just taken; retrying in the next round", "格子或端口刚被占用，下一轮重排")
			continue
		}
		q.grantLocked(e, got, ports[:e.need.N], now)
		ports = ports[e.need.N:]
	}
}

// QueueView is one waiting request in /status.
type QueueView struct {
	Position int      `json:"position"`
	Group    string   `json:"group,omitempty"`
	Size     int      `json:"size"`
	Arrived  int      `json:"arrived"`
	MinHz    float64  `json:"minRefreshHz,omitempty"`
	Owners   []string `json:"owners"`
	WaitedMS int64    `json:"waitedMs"`
	Reason   string   `json:"reason,omitempty"`
}

func (q *allocQueue) view(now time.Time) []QueueView {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := []QueueView{}
	for i, e := range q.entries {
		v := QueueView{Position: i + 1, Group: e.group, Size: e.need.N, Arrived: len(e.members), MinHz: e.need.MinHz, WaitedMS: now.Sub(e.since).Milliseconds(), Reason: e.reason}
		for _, m := range e.members {
			v.Owners = append(v.Owners, m.owner)
		}
		out = append(out, v)
	}
	return out
}

// QueueText is the readable text of a waiting request (for list and the tray).
func QueueText(v QueueView) string {
	need := alloc.Need{N: v.Size, MinHz: v.MinHz}.Desc()
	s := fmt.Sprintf(i18n.T("Queue position %d: %v (%s", "排队第 %d 位：%v（%s"), v.Position, v.Owners, need)
	if v.Group != "" {
		s += fmt.Sprintf(i18n.T(", group %s: %d/%d arrived", "，组 %s 已到 %d/%d"), v.Group, v.Arrived, v.Size)
	}
	s += fmt.Sprintf(i18n.T(", waited %d s)", "，已等 %d 秒）"), v.WaitedMS/1000)
	if v.Reason != "" {
		s += i18n.T(": ", "：") + v.Reason
	}
	return s
}

// SlotWaiters expands waiting requests to one entry per requester (slotWait in /status, for clients that look for their owner in the queue).
func SlotWaiters(q []QueueView, now time.Time) []state.Holder {
	var out []state.Holder
	for _, v := range q {
		for _, o := range v.Owners {
			out = append(out, state.Holder{Owner: o, At: now.UnixMilli() - v.WaitedMS})
		}
	}
	return out
}

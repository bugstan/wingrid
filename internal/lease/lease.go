// Package lease is the service lease table of serve (pure logic, platform-independent).
//
// A service lease is granted when HTTP /start asks for one with lease: each lease has a TTL of 60 seconds (from the grant or the last renewal,
// monotonic clock) and is checked every second. Leases expire separately; renewing one does not extend the others. Expiry, /stop, the idle
// cleanup of the tray and "the requester has disconnected" all go through the same single-flight close loop: entering closing calls OnClosing
// at once (releases the locks and queue entries of the instance), then the close is retried per instance (from 1 second, doubling, at most
// 30 seconds). Each attempt first checks only whether a receipt exists, and stops if so. If the close function reports normal / forced, the
// receipt is written; none or an error is no evidence, and the receipt is left to the process exit watcher (Finish). Receipts are kept for
// 1 hour, during which repeated Stop calls return the same one; then the record is deleted and "unknown means closed" applies.
// The table is only in memory and is empty after serve restarts.
package lease

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
	"time"

	"github.com/bugstan/wingrid/internal/i18n"
)

// Contract constants (same as constants in testdata/http-contract.json).
const (
	TTL            = 60 * time.Second // lifetime of a lease, from the grant or the last renewal
	ReceiptKeep    = time.Hour        // how long a receipt is kept after it is written; then the record is deleted
	RetryFirst     = time.Second      // first interval between close retries
	RetryMax       = 30 * time.Second // longest interval between close retries
	DefaultTimeout = 10 * time.Second // how long internal closes (expiry, idle cleanup) wait for a normal close
)

// stopExtra is how long Stop waits beyond timeout (5 seconds for the forced kill + 1 second margin; tests shorten it).
var stopExtra = 6 * time.Second

// Lease states.
const (
	Active  = "active"
	Closing = "closing"
	Closed  = "closed"
)

var (
	// ErrGone: the lease is unknown, expired, closing or closed (on renewal).
	ErrGone = i18n.Error("lease is no longer valid (unknown, expired, closing or closed), request a new one", "租约已失效（未知、已到期、正在关闭或已关闭），请重新申请")
	// ErrForbidden: the token does not match the one recorded for the lease.
	ErrForbidden = i18n.Error("instance token does not match the lease", "实例凭据与租约不符")
)

// Unconfirmed means that no close receipt arrived within the time limit (retries continue in the background).
type Unconfirmed struct {
	Attempts  int
	LastError string
}

func (e *Unconfirmed) Error() string {
	return fmt.Sprintf(i18n.T("close not confirmed yet (attempts: %d, last error: %s), retrying in the background", "关闭暂未确认（已尝试 %d 次：%s），后台继续重试"), e.Attempts, e.LastError)
}

// Receipt is a close receipt: closed is normal / forced / already-exited; unknown only occurs when Stop finds no record.
type Receipt struct {
	LeaseID     string `json:"leaseId"`
	Port        int    `json:"port"`
	PID         uint32 `json:"pid"`
	Created     int64  `json:"created"`
	Closed      string `json:"closed"`
	ConfirmedAt int64  `json:"confirmedAt,omitempty"` // Unix milliseconds
}

// Ident is the identity of the instance bound to a lease (never changes after the grant).
type Ident struct {
	ID      string
	Port    int
	PID     uint32
	Created int64
}

// View is a lease as shown in /status (without the lease id and the token).
type View struct {
	State          string `json:"state"`
	ExpiresInMS    int64  `json:"expiresInMs"`
	CloseAttempts  int    `json:"closeAttempts"`
	LastCloseError string `json:"lastCloseError,omitempty"`
}

// Config holds the external dependencies of the table (tests can inject them).
type Config struct {
	// Close closes the leased instance (checked by PID + creation time) and returns normal / forced / none; called in the close loop without the table lock.
	Close func(id Ident, reason string, timeout time.Duration) (string, error)
	// OnClosing is called once when a lease enters closing (releases the locks and queue entries of the instance), without the table lock.
	OnClosing func(id Ident)
	Now       func() time.Time                                 // default time.Now (monotonic clock)
	Sleep     func(d time.Duration, quit <-chan struct{}) bool // retry interval; returns false when quit is closed
	Logf      func(format string, a ...any)
}

type entry struct {
	Ident
	token    string
	state    string
	expires  time.Time
	receipt  *Receipt
	closedAt time.Time
	attempts int
	lastErr  string
	looping  bool
	loopTO   time.Duration // how long each attempt of the current close loop waits for a normal close
	done     chan struct{} // closed when the receipt is written
}

// Table is the lease table.
type Table struct {
	cfg      Config
	mu       sync.Mutex
	leases   map[string]*entry
	quit     chan struct{}
	quitOnce sync.Once
}

// New creates a lease table (nothing expires before Run).
func New(cfg Config) *Table {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Sleep == nil {
		cfg.Sleep = func(d time.Duration, quit <-chan struct{}) bool {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-t.C:
				return true
			case <-quit:
				return false
			}
		}
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	return &Table{cfg: cfg, leases: map[string]*entry{}, quit: make(chan struct{})}
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return "lease-" + hex.EncodeToString(b[:])
}

// Grant grants a lease: token is the instance token; later renewals and closes by lease are checked against it.
func (t *Table) Grant(port int, pid uint32, created int64, token string) Ident {
	t.mu.Lock()
	defer t.mu.Unlock()
	e := &entry{Ident: Ident{ID: newID(), Port: port, PID: pid, Created: created}, token: token, state: Active,
		expires: t.cfg.Now().Add(TTL), done: make(chan struct{})}
	t.leases[e.ID] = e
	return e.Ident
}

// Renew resets the expiry to now + TTL. ErrGone if the lease is unknown, not active or expired; ErrForbidden if the token does not match.
func (t *Table) Renew(id, token string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	e := t.leases[id]
	if e == nil {
		return ErrGone
	}
	if e.token != token {
		return ErrForbidden
	}
	now := t.cfg.Now()
	if e.state != Active || !now.Before(e.expires) {
		return ErrGone // an expired lease cannot be revived: the next check moves it to closing
	}
	e.expires = now.Add(TTL)
	return nil
}

// Active reports whether a lease is still active (one that has expired but has not been checked yet also counts; the next check closes it).
func (t *Table) Active(id string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	e := t.leases[id]
	return e != nil && e.state == Active
}

// View returns the view of a lease; false if unknown.
func (t *Table) View(id string) (View, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e := t.leases[id]
	if e == nil {
		return View{}, false
	}
	// The view only knows active / closing: in the short time when the receipt is written (closed) but the instance is still in /status, it also reports closing
	v := View{State: Closing, CloseAttempts: e.attempts, LastCloseError: e.lastErr}
	if e.state == Active {
		v.State = Active
		v.ExpiresInMS = max(0, e.expires.Sub(t.cfg.Now()).Milliseconds())
	}
	return v, true
}

// startCloseLocked starts the close (single-flight): active becomes closing (returns the OnClosing call, to be made outside the lock) and a close loop starts if none is running. The caller holds t.mu.
func (t *Table) startCloseLocked(e *entry, reason string, timeout time.Duration) func() {
	if e.receipt != nil {
		return func() {}
	}
	after := func() {}
	if e.state == Active {
		e.state = Closing
		if t.cfg.OnClosing != nil {
			id := e.Ident
			after = func() { t.cfg.OnClosing(id) }
		}
		t.cfg.Logf("lease %s (port %d, PID %d) starts closing: %s", e.ID, e.Port, e.PID, reason)
	}
	if !e.looping {
		e.looping, e.loopTO = true, timeout
		go t.loop(e, reason, timeout)
	}
	return after
}

// Close starts closing the leased instance (expiry, idle cleanup, requester disconnected) without waiting for the receipt. Does nothing for unknown or closed leases.
func (t *Table) Close(id, reason string, timeout time.Duration) {
	t.mu.Lock()
	e := t.leases[id]
	if e == nil {
		t.mu.Unlock()
		return
	}
	after := t.startCloseLocked(e, reason, timeout)
	t.mu.Unlock()
	after()
}

// Done returns the channel that is closed when the receipt is written; nil for an unknown lease.
func (t *Table) Done(id string) <-chan struct{} {
	t.mu.Lock()
	defer t.mu.Unlock()
	if e := t.leases[id]; e != nil {
		return e.done
	}
	return nil
}

// Stop closes the leased instance and waits for the receipt (idempotent): an unknown lease returns a receipt with closed=unknown, a token that does not match ErrForbidden.
// timeout is how long to wait for a normal close; without a receipt within timeout + 6 seconds it returns *Unconfirmed (retries continue in the background).
// If another initiator already runs the close loop with a longer timeout, that timeout counts, so that one complete attempt fits into the wait.
// Canceling ctx only ends the wait, not the close.
func (t *Table) Stop(ctx context.Context, id, token, reason string, timeout time.Duration) (Receipt, error) {
	t.mu.Lock()
	e := t.leases[id]
	if e == nil {
		t.mu.Unlock()
		return Receipt{LeaseID: id, Closed: "unknown"}, nil
	}
	if e.token != token {
		t.mu.Unlock()
		return Receipt{}, ErrForbidden
	}
	if e.receipt != nil {
		r := *e.receipt
		t.mu.Unlock()
		return r, nil
	}
	after := t.startCloseLocked(e, reason, timeout)
	// Another initiator may already run the loop with a longer timeout: wait at least for one complete attempt of it
	wait := max(timeout, e.loopTO) + stopExtra
	t.mu.Unlock()
	after()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-e.done:
		t.mu.Lock()
		r := *e.receipt
		t.mu.Unlock()
		return r, nil
	case <-ctx.Done():
		return Receipt{}, ctx.Err()
	case <-timer.C:
	case <-t.quit:
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if e.receipt != nil {
		return *e.receipt, nil
	}
	return Receipt{}, &Unconfirmed{Attempts: e.attempts, LastError: e.lastErr}
}

// Finish writes the receipt (an existing one is kept, not overwritten), sets the lease to closed and returns the final receipt. Returns false for an unknown lease.
func (t *Table) Finish(id, mode string) (Receipt, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e := t.leases[id]
	if e == nil {
		return Receipt{}, false
	}
	if e.receipt == nil {
		now := t.cfg.Now()
		e.receipt = &Receipt{LeaseID: e.ID, Port: e.Port, PID: e.PID, Created: e.Created, Closed: mode, ConfirmedAt: now.UnixMilli()}
		e.state, e.closedAt = Closed, now
		close(e.done)
	}
	return *e.receipt, true
}

func (t *Table) hasReceipt(e *entry) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return e.receipt != nil
}

// loop is the close retry loop of one lease: each attempt first checks only whether a receipt exists; normal / forced write the receipt, none and errors are no evidence.
func (t *Table) loop(e *entry, reason string, timeout time.Duration) {
	defer func() {
		t.mu.Lock()
		e.looping = false
		t.mu.Unlock()
	}()
	delay := RetryFirst
	for {
		if t.hasReceipt(e) {
			return
		}
		mode, err := t.cfg.Close(e.Ident, reason, timeout)
		if err == nil && (mode == "normal" || mode == "forced") {
			t.mu.Lock()
			e.attempts++
			t.mu.Unlock()
			t.Finish(e.ID, mode)
			return
		}
		msg := i18n.T("instance not in the snapshot, waiting for the process exit to be confirmed", "快照里没有该实例，等待进程退出确认")
		if err != nil {
			msg = err.Error()
		}
		t.mu.Lock()
		e.attempts++
		e.lastErr = msg
		t.mu.Unlock()
		if t.hasReceipt(e) {
			return
		}
		t.cfg.Logf("lease %s (port %d, PID %d) close not confirmed (%s), retrying in %v", e.ID, e.Port, e.PID, msg, delay)
		if !t.cfg.Sleep(delay, t.quit) {
			return
		}
		delay = min(delay*2, RetryMax)
	}
}

// Tick runs one check: expired active leases move to closing and start to close; records whose receipt is older than ReceiptKeep are deleted.
func (t *Table) Tick() {
	now := t.cfg.Now()
	var after []func()
	t.mu.Lock()
	for id, e := range t.leases {
		switch {
		case e.state == Active && !now.Before(e.expires):
			after = append(after, t.startCloseLocked(e, "lease expired (not renewed for 60 seconds)", DefaultTimeout))
		case e.receipt != nil && now.Sub(e.closedAt) >= ReceiptKeep:
			delete(t.leases, id)
		}
	}
	t.mu.Unlock()
	for _, f := range after {
		f()
	}
}

// Run checks once per second until Shutdown.
func (t *Table) Run() {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-t.quit:
			return
		case <-tick.C:
			t.Tick()
		}
	}
}

// Shutdown stops the checks and all close retries (when serve exits).
func (t *Table) Shutdown() { t.quitOnce.Do(func() { close(t.quit) }) }

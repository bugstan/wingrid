package serve

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/bugstan/wingrid/internal/lease"
)

// Receipts live in the lease table: asking again by lease within the retention time (1 hour) returns the same one; after 1 hour it is deleted with its record (then unknown), so the table does not grow forever.
func TestLeaseReceiptsExpire(t *testing.T) {
	var mu sync.Mutex
	now := time.Unix(1_790_000_000, 0)
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	s := &server{live: map[int]*liveInst{}, leases: lease.New(lease.Config{Close: noClose, Now: clock})}
	g := s.leases.Grant(9533, 41, 123, "tok")
	l := &liveInst{port: 9533, pid: 41, created: 123, leaseID: g.ID}
	s.live[l.port] = l
	s.leaseExit(l)
	first := receiptOf(t, s, g.ID)
	mu.Lock()
	now = now.Add(lease.ReceiptKeep - time.Minute)
	mu.Unlock()
	s.leases.Tick()
	if again := receiptOf(t, s, g.ID); again != first || again.Closed != "already-exited" {
		t.Fatalf("the same receipt should be returned within the retention time: %+v %+v", first, again)
	}
	mu.Lock()
	now = now.Add(time.Minute)
	mu.Unlock()
	s.leases.Tick()
	if r, _ := s.leases.Stop(context.Background(), g.ID, "tok", "test", 0); r.Closed != "unknown" {
		t.Fatalf("the record should be deleted after 1 hour: %+v", r)
	}
}

package serve

import (
	"context"
	"testing"
	"time"

	"github.com/bugstan/wingrid/internal/lease"
)

func noClose(lease.Ident, string, time.Duration) (string, error) { return "none", nil }

// receiptOf gets the receipt of a lease (the token is "tok").
func receiptOf(t *testing.T, s *server, id string) lease.Receipt {
	t.Helper()
	r, err := s.leases.Stop(context.Background(), id, "tok", "test", 0)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// When the closing side has taken over (stopping), the process exit must not write already-exited first; the final receipt has the real mode confirmed by the closing side.
func TestStopOwnedExitKeepsRealMode(t *testing.T) {
	s := &server{live: map[int]*liveInst{}, leases: lease.New(lease.Config{Close: noClose})}
	g := s.leases.Grant(9533, 41, 123, "tok")
	l := &liveInst{port: 9533, pid: 41, created: 123, leaseID: g.ID}
	s.live[l.port] = l
	l.stopping = true
	s.leaseExit(l) // the process exits before the closing side confirms
	select {
	case <-s.leases.Done(g.ID):
		t.Fatal("exited should not write a receipt while stopping")
	default:
	}
	if s.live[l.port] != nil {
		t.Fatal("the live record should be removed")
	}
	s.finishStopLease(l, "normal")
	if r := receiptOf(t, s, g.ID); r.Closed != "normal" || r.PID != 41 || r.Created != 123 || r.ConfirmedAt == 0 {
		t.Fatalf("the receipt should be normal: %+v", r)
	}
}

// The process exits after the closing side cleared its mark, or the instance exits by itself: already-exited is still written; an existing real receipt is not overwritten.
func TestSelfExitStillAlreadyExited(t *testing.T) {
	s := &server{live: map[int]*liveInst{}, leases: lease.New(lease.Config{Close: noClose})}
	g := s.leases.Grant(9533, 41, 123, "tok")
	l := &liveInst{port: 9533, pid: 41, created: 123, leaseID: g.ID}
	s.live[l.port] = l
	s.leaseExit(l)
	select {
	case <-s.leases.Done(g.ID):
	default:
		t.Fatal("after exiting by itself the receipt should be written (lease closed)")
	}
	s.finishStopLease(l, "forced") // an existing receipt is kept
	if r := receiptOf(t, s, g.ID); r.Closed != "already-exited" {
		t.Fatalf("an existing receipt should not be overwritten: %+v", r)
	}
	// An instance without a lease (no leaseID) writes no receipt
	o := &liveInst{port: 9534, pid: 5}
	s.live[o.port] = o
	s.leaseExit(o)
	if s.live[o.port] != nil {
		t.Fatal("the live record of an instance without a lease should be removed too")
	}
}

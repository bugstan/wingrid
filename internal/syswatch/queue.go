package syswatch

import (
	"context"
	"sync"
)

// queue is an unbounded event forwarder: push on the message thread never blocks (it must neither stall the window
// procedure nor lose events such as a session lock). A forwarding goroutine sends the events to out in order; after
// close it sends the rest and then closes out. After ctx is canceled nothing is delivered any more (dropped); it only
// waits for close.
type queue struct {
	ctx    context.Context
	mu     sync.Mutex
	buf    []Event
	done   bool
	signal chan struct{}
	out    chan Event
	closed chan struct{} // closed once close is called
}

func newQueue(ctx context.Context) *queue {
	q := &queue{ctx: ctx, signal: make(chan struct{}, 1), out: make(chan Event, 16), closed: make(chan struct{})}
	go q.run()
	return q
}

func (q *queue) push(ev Event) {
	q.mu.Lock()
	if !q.done {
		q.buf = append(q.buf, ev)
	}
	q.mu.Unlock()
	q.wake()
}

func (q *queue) close() {
	q.mu.Lock()
	if !q.done {
		q.done = true
		close(q.closed)
	}
	q.mu.Unlock()
	q.wake()
}

func (q *queue) wake() {
	select {
	case q.signal <- struct{}{}:
	default:
	}
}

func (q *queue) run() {
	defer close(q.out)
	for range q.signal {
		q.mu.Lock()
		evs, done := q.buf, q.done
		q.buf = nil
		q.mu.Unlock()
		for _, ev := range evs {
			select {
			case q.out <- ev:
			case <-q.ctx.Done():
			}
		}
		if done {
			return
		}
	}
}

package agenttap

import (
	"sync"

	"github.com/inorbithr/ahto/src/internal/broadcast"
)

// Ring keeps the last packets the tap saw, for the live view to read. It is the only
// store: nothing is written to disk, and a packet older than the ring's size is gone.
// Every slot owns its buffers and reuses them, so once each slot has held a packet as
// big as the next, Push does not allocate.
type Ring struct {
	mu    sync.Mutex
	slots []Packet
	last  uint64 // the Seq of the newest packet; 0 while empty
	sig   broadcast.Signal
}

// NewRing returns a ring that holds the last n packets; n below 1 means 1.
func NewRing(n int) *Ring {
	return &Ring{slots: make([]Packet, max(n, 1))}
}

// Push records a copy of p and returns its Seq, the first being 1. It wakes every
// watcher waiting on C. p stays the caller's.
func (r *Ring) Push(p *Packet) uint64 {
	r.mu.Lock()
	r.last++
	seq := r.last
	s := &r.slots[(seq-1)%uint64(len(r.slots))]
	p.copyTo(s)
	s.Seq = seq
	r.mu.Unlock()
	r.sig.Notify()
	return seq
}

// Since copies into dst the packets from Seq from on, as many as cap(dst) holds, and
// returns them with the Seq to ask for next. dst's buffers are reused, so a reader that
// passes the same dst each time does not allocate. dropped counts the packets from
// asked for that the ring no longer holds; from 0 means the oldest it holds, with
// nothing dropped. A from past the newest packet (a ring that started again) reads on
// from the newest.
func (r *Ring) Since(from uint64, dst []Packet) (out []Packet, next, dropped uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	oldest := uint64(1)
	if n := uint64(len(r.slots)); r.last > n {
		oldest = r.last - n + 1
	}
	switch {
	case from == 0:
		from = oldest
	case from < oldest:
		dropped, from = oldest-from, oldest
	case from > r.last+1:
		from = r.last + 1
	}
	out = dst[:0]
	for seq := from; seq <= r.last && len(out) < cap(out); seq++ {
		out = out[:len(out)+1]
		r.slots[(seq-1)%uint64(len(r.slots))].copyTo(&out[len(out)-1])
	}
	return out, from + uint64(len(out)), dropped
}

// Last is the Seq of the newest packet, 0 while the ring is empty.
func (r *Ring) Last() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last
}

// C is closed at the next Push. Take it before Since, so a packet pushed after the read
// is never missed.
func (r *Ring) C() <-chan struct{} { return r.sig.C() }

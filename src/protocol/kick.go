package protocol

import "sync"

// openStreams are the streams that are open and rechecked, by the person each runs as: the
// registry Gateway.Kick reads (RFC 0059, D5). A stream is added once it opens and dropped when
// it closes, so the registry costs one lock a stream, never one a call.
type openStreams struct {
	mu sync.Mutex
	by map[string]map[*Stream]struct{}
}

func (o *openStreams) add(person string, s *Stream) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.by == nil {
		o.by = map[string]map[*Stream]struct{}{}
	}
	set := o.by[person]
	if set == nil {
		set = map[*Stream]struct{}{}
		o.by[person] = set
	}
	set[s] = struct{}{}
}

func (o *openStreams) del(person string, s *Stream) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if set := o.by[person]; set != nil {
		delete(set, s)
		if len(set) == 0 {
			delete(o.by, person)
		}
	}
}

// Kick runs, now, the recheck (Identity.Recheck) of every open stream of person, and ends each
// one it refuses with that refusal, as the recheck on a message or the idle one would. It
// asks nothing new: the decision is the one Authorize gives the stream's next message, taken
// at the moment the log changed instead of the next message or the next tick. It returns how
// many streams it ended. A person with no open stream costs one map lookup.
func (g *Gateway) Kick(person string) int {
	g.open.mu.Lock()
	set := g.open.by[person]
	streams := make([]*Stream, 0, len(set))
	for s := range set {
		streams = append(streams, s)
	}
	g.open.mu.Unlock()
	n := 0
	for _, s := range streams {
		if s.recheck() != nil {
			s.cancel()
			n++
		}
	}
	return n
}

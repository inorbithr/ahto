package egress

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"sync"
	"time"
)

// The channel between a run's gate and the one who started the run (RFC 0061, "The
// channel"): JSON objects, one a line, over the two ends of a connected pair. The other end
// is the Asker's face. The gate never waits for it, and nothing of it is logged.

const (
	channelLine    = 2048 // the most a line may hold, its newline apart
	channelQueue   = 32   // messages waiting to be written
	channelVersion = 1
)

var errChannelGone = errors.New("egress: the channel has ended")

// Messages from the gate. No field holds a program, tab or project name (R16): the only
// text from outside ahto is the host.
type (
	helloMessage struct {
		Type     string `json:"type"` // hello
		Version  int    `json:"version"`
		Port     int    `json:"port"`
		Password string `json:"password"`
		Hold     string `json:"hold"`
		Always   bool   `json:"always"` // whether "always" can be kept
	}
	openQuestion struct {
		ID      string `json:"id"`
		Host    string `json:"host"`
		Port    uint16 `json:"port"`
		Reason  string `json:"reason"`
		Seconds int    `json:"seconds"`
		Tries   int    `json:"tries"`
	}
	askMessage struct {
		Type string `json:"type"` // ask
		openQuestion
	}
	triesMessage struct {
		Type  string `json:"type"` // tries
		ID    string `json:"id"`
		Tries int    `json:"tries"`
	}
	openMessage struct {
		Type string         `json:"type"` // open
		Open []openQuestion `json:"open"`
	}
	endMessage struct {
		Type string `json:"type"` // end
	}
)

// channelMessage is a message to the gate.
type channelMessage struct {
	Type, ID, Answer string
}

// readMessage reads one line. It reports false for a line that is not a JSON object. Names
// of fields are matched as written; an unknown field, and a field that is not a string, is
// left out.
func readMessage(line []byte) (channelMessage, bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(line, &fields) != nil || fields == nil {
		return channelMessage{}, false
	}
	text := func(name string) (s string) {
		if json.Unmarshal(fields[name], &s) != nil {
			return ""
		}
		return s
	}
	return channelMessage{Type: text("type"), ID: text("id"), Answer: text("answer")}, true
}

// encode is m as one line.
func encode(m any) []byte {
	b, _ := json.Marshal(m) // the messages hold strings and numbers only
	return append(b, '\n')
}

type channelReply struct {
	answer Answer
	err    error
}

// sent is a question the other side was told of and has not answered.
type sent struct {
	ctx    context.Context
	q      Question
	reply  chan channelReply // holds one: the first answer (R19)
	queued bool              // a tries message is waiting to be written
}

// outgoing is a message in the queue: a line, or the tries of a question, read when written.
type outgoing struct {
	line  []byte
	tries string // the question's id
}

// channel is the gate's end. It is the gate's Asker.
type channel struct {
	conn io.ReadWriteCloser
	// onEnd hears an `end` from the other side, onStop a `stop` answer, onGone the end of
	// the channel, once. Each runs on the goroutine that found out and must not block; the
	// next message is read after it returned, so no later one overtakes it. None of them
	// may use the channel.
	onEnd, onStop, onGone func()

	mu       sync.Mutex
	out      []outgoing
	open     map[string]*sent
	gone     bool
	flushing bool // the writer ends once the queue is empty

	wake    chan struct{} // holds one: the queue changed
	dead    chan struct{} // closed when the channel has ended
	written chan struct{} // closed when the writer returned
}

func newChannel(conn io.ReadWriteCloser) *channel {
	return &channel{conn: conn, onEnd: func() {}, onStop: func() {}, onGone: func() {}, open: map[string]*sent{},
		wake: make(chan struct{}, 1), dead: make(chan struct{}), written: make(chan struct{})}
}

// start reads and writes until the channel ends.
func (c *channel) start() {
	go c.write()
	go c.read()
}

// die ends the channel. It never waits.
func (c *channel) die() {
	c.mu.Lock()
	was := c.gone
	c.gone, c.out = true, nil
	c.mu.Unlock()
	if was {
		return
	}
	c.onGone() // first: a question that ends below must find the asking hushed
	close(c.dead)
	_ = c.conn.Close() // unblocks a read or a write in flight
}

// finish queues `end`, gives the queue within to be written and ends the channel.
func (c *channel) finish(within time.Duration) {
	c.send(encode(endMessage{Type: "end"}))
	c.mu.Lock()
	c.flushing = true
	c.mu.Unlock()
	c.signal()
	t := time.NewTimer(within)
	defer t.Stop()
	select {
	case <-c.written:
	case <-t.C:
	}
	c.die()
}

func (c *channel) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// push queues m and reports whether the channel can go on. A full queue gives up a tries
// message, the new one or a waiting one; with none to give up, the channel must end (R17).
// The caller holds c.mu.
func (c *channel) push(m outgoing) bool {
	if c.gone {
		return true
	}
	if len(c.out) >= channelQueue {
		i := len(c.out) // the new one
		if m.tries == "" {
			if i = slices.IndexFunc(c.out, func(o outgoing) bool { return o.tries != "" }); i < 0 {
				return false
			}
		}
		id := m.tries
		if i < len(c.out) {
			id = c.out[i].tries
			c.out = slices.Delete(c.out, i, i+1)
		}
		if s := c.open[id]; s != nil {
			s.queued = false
		}
		if m.tries != "" {
			return true
		}
	}
	c.out = append(c.out, m)
	c.signal()
	return true
}

// send queues a line that may not be dropped.
func (c *channel) send(line []byte) {
	c.mu.Lock()
	ok := c.push(outgoing{line: line})
	c.mu.Unlock()
	if !ok {
		c.die()
	}
}

// write is the one writer.
func (c *channel) write() {
	defer close(c.written)
	for {
		c.mu.Lock()
		if len(c.out) == 0 {
			done := c.gone || c.flushing
			c.mu.Unlock()
			if done {
				return
			}
			select {
			case <-c.wake:
				continue
			case <-c.dead:
				return
			}
		}
		m := c.out[0]
		c.out = slices.Delete(c.out, 0, 1)
		if m.tries != "" {
			s := c.open[m.tries]
			if s == nil {
				c.mu.Unlock()
				continue
			}
			s.queued = false
			m.line = encode(triesMessage{Type: "tries", ID: m.tries, Tries: s.q.Tries()})
		}
		c.mu.Unlock()
		if _, err := c.conn.Write(m.line); err != nil {
			c.die()
			return
		}
	}
}

// read handles the other side's messages, in the order they came.
func (c *channel) read() {
	defer c.die()
	r := bufio.NewReaderSize(c.conn, channelLine+1) // a line and its newline
	for {
		// A line that does not fit, and the end of the stream, both end the channel; what
		// came without a newline is no message.
		line, err := r.ReadSlice('\n')
		if err != nil {
			return
		}
		c.handle(line)
	}
}

// handle acts on one line. A line it cannot read, a type it does not know and an answer it
// does not know are dropped.
func (c *channel) handle(line []byte) {
	m, ok := readMessage(line)
	if !ok {
		return
	}
	switch m.Type {
	case "answer":
		answers := map[string]Answer{"run": AnswerRun, "always": AnswerAlways, "no": AnswerNo, "stop": AnswerStop}
		if a, ok := answers[m.Answer]; ok {
			c.answer(m.ID, channelReply{answer: a})
		}
	case "closed":
		c.answer(m.ID, channelReply{err: ErrClosed})
	case "full":
		c.answer(m.ID, channelReply{err: ErrNotShown})
	case "sync":
		c.sync()
	case "end":
		c.onEnd()
	}
}

// answer gives a question its first answer. A second one, an unknown id and a question that
// ended change nothing.
func (c *channel) answer(id string, a channelReply) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.open[id]; s != nil {
		delete(c.open, id)
		if a.answer == AnswerStop {
			c.onStop()
		}
		s.reply <- a
	}
}

func describe(q Question) openQuestion {
	return openQuestion{ID: q.ID, Host: q.Host, Port: q.Port, Reason: q.Reason,
		Seconds: max(0, int(time.Until(q.Until)/time.Second)), Tries: q.Tries()}
}

// sync sends every open question again, as one message, also when there is none.
func (c *channel) sync() {
	c.mu.Lock()
	open := []openQuestion{}
	for _, s := range c.open {
		if s.ctx.Err() == nil { // one that ended and is not yet taken out is not open
			open = append(open, describe(s.q))
		}
	}
	slices.SortFunc(open, func(a, b openQuestion) int { return a.Seconds - b.Seconds })
	ok := c.push(outgoing{line: encode(openMessage{Type: "open", Open: open})})
	c.mu.Unlock()
	if !ok {
		c.die()
	}
}

// Ask sends q to the other side and waits for its answer.
func (c *channel) Ask(ctx context.Context, q Question) (Answer, error) {
	s := &sent{ctx: ctx, q: q, reply: make(chan channelReply, 1)}
	c.mu.Lock()
	if c.gone {
		c.mu.Unlock()
		return AnswerNo, errChannelGone
	}
	c.open[q.ID] = s
	ok := c.push(outgoing{line: encode(askMessage{Type: "ask", openQuestion: describe(q)})})
	c.mu.Unlock()
	if !ok {
		c.die()
	}
	defer func() {
		c.mu.Lock()
		delete(c.open, q.ID)
		c.mu.Unlock()
	}()
	select {
	case a := <-s.reply:
		return a.answer, a.err
	case <-ctx.Done():
		return AnswerNo, ctx.Err()
	case <-c.dead:
		return AnswerNo, errChannelGone
	}
}

// tried queues the new count of tries of an open question, at most one at a time, so a
// program's retries cannot fill the queue.
func (c *channel) tried(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.open[id]; s != nil && !s.queued {
		s.queued = true
		c.push(outgoing{tries: id}) // never ends the channel
	}
}

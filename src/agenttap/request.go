package agenttap

import (
	"bytes"
	"hash/maphash"
	"sync"
)

// ToolDef is one tool a request offered the model. Its schema is counted, not kept.
type ToolDef struct {
	Name   []byte // the tool's name; empty for a whole MCP server the provider connects to
	Server []byte // the MCP server, from the provider's field or the mcp__server__tool name
	Bytes  int    // raw bytes of the definition, schema included
}

// Request is what Read found in a request body: the model asked for and what the context
// spends on tools, system text and messages. The byte slices are the Request's own and
// stay valid until its next Read.
type Request struct {
	Model        []byte
	Stream       bool
	Tools        []ToolDef // the tools offered, the first maxTools of them
	ToolBytes    int       // raw bytes of every tool definition offered
	SystemBytes  int       // raw bytes of the system prompt and instructions
	MessageBytes int       // raw bytes of the conversation, system messages apart
	Messages     int       // messages in the conversation, system messages apart
}

// Read reads a request body in any of the three formats; false when it is not a JSON
// object. It allocates only while its buffers grow.
func (r *Request) Read(body []byte) bool {
	*r = Request{Model: r.Model[:0], Tools: r.Tools[:0]}
	m, ok := object(body)
	if !ok {
		return false
	}
	for {
		k, v, ok := m.next()
		if !ok {
			break
		}
		switch string(k) {
		case "model":
			set(&r.Model, v)
		case "stream":
			r.Stream = string(v) == "true"
		case "tools":
			e, _ := array(v)
			for {
				t, ok := e.next()
				if !ok {
					break
				}
				r.readTool(t)
			}
		case "mcp_servers":
			e, _ := array(v)
			for {
				s, ok := e.next()
				if !ok {
					break
				}
				r.ToolBytes += len(s)
				if d := r.def(); d != nil {
					set(&d.Server, member(s, "name"))
					d.Bytes = len(s)
				}
			}
		case "system", "instructions":
			r.SystemBytes += len(v)
		case "messages", "input":
			r.readMessages(v)
		}
	}
	return !m.bad
}

// def returns the next tool slot, reusing its buffers; nil past maxTools.
func (r *Request) def() *ToolDef {
	if len(r.Tools) >= maxTools {
		return nil
	}
	var d *ToolDef
	r.Tools, d = grow(r.Tools)
	*d = ToolDef{Name: d.Name[:0], Server: d.Server[:0]}
	return d
}

// readTool reads one tool definition: a function or custom tool, a provider's own tool
// (named by its type), or an MCP server the provider connects to for the model.
func (r *Request) readTool(v []byte) {
	r.ToolBytes += len(v)
	d := r.def()
	if d == nil {
		return
	}
	d.Bytes = len(v)
	var typ, name, fn, server []byte
	m, _ := object(v)
	for {
		k, val, ok := m.next()
		if !ok {
			break
		}
		switch string(k) {
		case "type":
			typ = val
		case "name":
			name = val
		case "function":
			fn = val
		case "server_label", "mcp_server_name":
			server = val
		}
	}
	if len(str(server)) > 0 {
		set(&d.Server, server)
		set(&d.Name, name)
		return
	}
	switch {
	case len(str(name)) > 0:
	case len(str(member(fn, "name"))) > 0:
		name = member(fn, "name")
	default:
		name = typ
	}
	set(&d.Name, name)
	if s, _, ok := SplitMCPName(d.Name); ok {
		d.Server = append(d.Server, s...)
	}
}

// readMessages reads the conversation: a string is one message; in an array, system and
// developer messages count as system text.
func (r *Request) readMessages(v []byte) {
	if _, ok := rawString(v); ok {
		r.Messages++
		r.MessageBytes += len(v)
		return
	}
	e, _ := array(v)
	for {
		msg, ok := e.next()
		if !ok {
			return
		}
		switch string(str(member(msg, "role"))) {
		case "system", "developer":
			r.SystemBytes += len(msg)
		default:
			r.Messages++
			r.MessageBytes += len(msg)
		}
	}
}

// ToolSet is the tools a request offered. Turns that offer the same tools share one
// ToolSet, made once and never changed after: a packet holds a pointer to it, not a copy.
type ToolSet struct {
	Tools []ToolDef // the first maxTools offered
	Bytes int       // raw bytes of every tool definition offered
}

// maxToolSets bounds the tool sets the tap remembers; past it it starts again, and
// packets keep the sets they point to.
const maxToolSets = 256

// toolSets interns the tool sets requests offer. An agent offers the same tools turn
// after turn, so after its first turn a lookup finds the set and allocates nothing.
type toolSets struct {
	seed maphash.Seed
	mu   sync.Mutex
	sets map[uint64]*ToolSet
}

func newToolSets() *toolSets {
	return &toolSets{seed: maphash.MakeSeed(), sets: make(map[uint64]*ToolSet)}
}

// get is the interned set of the tools r offered, or nil when it offered none.
func (s *toolSets) get(r *Request) *ToolSet {
	if len(r.Tools) == 0 && r.ToolBytes == 0 {
		return nil
	}
	var h maphash.Hash
	h.SetSeed(s.seed)
	for i := range r.Tools {
		d := &r.Tools[i]
		_, _ = h.Write(d.Name)
		_ = h.WriteByte(0)
		_, _ = h.Write(d.Server)
		_ = h.WriteByte(0)
		writeInt(&h, d.Bytes)
	}
	writeInt(&h, r.ToolBytes)
	key := h.Sum64()

	s.mu.Lock()
	defer s.mu.Unlock()
	if ts := s.sets[key]; ts != nil && ts.same(r) {
		return ts
	}
	if len(s.sets) >= maxToolSets {
		clear(s.sets)
	}
	ts := &ToolSet{Tools: make([]ToolDef, len(r.Tools)), Bytes: r.ToolBytes}
	for i := range r.Tools {
		d := &r.Tools[i]
		ts.Tools[i] = ToolDef{Name: bytes.Clone(d.Name), Server: bytes.Clone(d.Server), Bytes: d.Bytes}
	}
	s.sets[key] = ts
	return ts
}

// same reports whether ts holds the tools r offered.
func (ts *ToolSet) same(r *Request) bool {
	if ts.Bytes != r.ToolBytes || len(ts.Tools) != len(r.Tools) {
		return false
	}
	for i := range r.Tools {
		a, b := &ts.Tools[i], &r.Tools[i]
		if a.Bytes != b.Bytes || !bytes.Equal(a.Name, b.Name) || !bytes.Equal(a.Server, b.Server) {
			return false
		}
	}
	return true
}

func writeInt(h *maphash.Hash, n int) {
	var b [8]byte
	for i := range b {
		b[i] = byte(n >> (8 * i))
	}
	_, _ = h.Write(b[:])
}

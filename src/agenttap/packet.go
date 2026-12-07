package agenttap

import (
	"time"

	"github.com/inorbithr/ahto/sdk/go/probe"
	"github.com/inorbithr/ahto/src/internal/jsonmask"
	"github.com/inorbithr/ahto/src/internal/redact"
)

// Kind says what a packet records.
type Kind uint8

// The kinds of packet. A model request and its response are one exchange; the tool
// calls, MCP calls and skill loads are what the response asked for. A hook run and an
// MCP server connection come from the agent's own OpenTelemetry events, not its traffic.
const (
	KindModelRequest Kind = iota + 1
	KindModelResponse
	KindToolCall
	KindToolResult
	KindMCPCall
	KindSkillLoad
	KindHook
	KindMCPConnect
)

var kindNames = [...]string{"", "model_request", "model_response", "tool_call", "tool_result", "mcp_call", "skill_load", "hook", "mcp_connect"}

func (k Kind) String() string {
	if int(k) < len(kindNames) {
		return kindNames[k]
	}
	return "unknown"
}

// ParseKind is the kind named s, or 0 when no kind has that name.
func ParseKind(s string) Kind {
	for k := KindModelRequest; int(k) < len(kindNames); k++ {
		if kindNames[k] == s {
			return k
		}
	}
	return 0
}

// Dir is which way a packet went: out from the agent, or in to it.
type Dir uint8

// The directions.
const (
	DirOut Dir = iota + 1
	DirIn
)

func (d Dir) String() string {
	switch d {
	case DirOut:
		return "out"
	case DirIn:
		return "in"
	}
	return "unknown"
}

// The most a packet keeps of what it was given: more headers are not kept, a longer
// header value or field is cut, and a body is cut to MaxBody.
const (
	maxHeaders = 64
	maxField   = 1024
	// MaxBody is the most bytes of a body a packet keeps.
	MaxBody = 4 << 10
)

// Header is one header as a packet keeps it, its value masked when the name looks secret.
type Header struct {
	Name, Value []byte
}

// Packet is one thing an agent sent or received, as the tap saw it pass. Its byte
// fields are its own: a ring copies them into buffers it reuses, so recording a packet
// does not allocate once the ring is warm. Body is empty unless bodies are kept.
type Packet struct {
	Seq  uint64 // set by the ring; 1 is the first
	Time time.Time
	Kind Kind
	Dir  Dir

	Agent    []byte // "claude", "codex", "grok", or the client's own name
	Provider []byte // the tap route the traffic went through
	Session  []byte
	Turn     uint64 // the exchange's number within the session
	Model    []byte
	Name     []byte // the tool or skill
	Server   []byte // the MCP server, for an MCP call
	CallID   []byte // the provider's tool call id; a hook's result and the wire's for one call share it
	Error    []byte

	Status           int
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	Latency          time.Duration
	TTFT             time.Duration
	Bytes            int64
	// On a call: a hash of its arguments (argHash), so a retry with the same arguments
	// can be told apart; 0 when it had none. The arguments are never kept.
	ArgsHash uint64

	// On a model response: what the turn's request spent its context on. Tools is shared
	// with every turn that offered the same tools and never changed.
	Tools        *ToolSet
	SystemBytes  int64 // raw bytes of the system prompt and instructions
	MessageBytes int64 // raw bytes of the conversation, system messages apart

	Headers []Header
	Body    []byte
	BodyCut bool
}

// Reset empties p, keeping its buffers.
func (p *Packet) Reset() {
	hs, body := p.Headers[:0], p.Body[:0]
	agent, provider, session, model, name, server, call, errb := p.Agent[:0], p.Provider[:0], p.Session[:0], p.Model[:0], p.Name[:0], p.Server[:0], p.CallID[:0], p.Error[:0]
	*p = Packet{Agent: agent, Provider: provider, Session: session, Model: model, Name: name, Server: server, CallID: call, Error: errb, Headers: hs, Body: body}
}

// Reported says whether the agent reported p itself over OpenTelemetry, rather than the
// tap reading it off the wire. A reported skill load can be the same load as a Skill call
// the wire showed, so the two are counted apart.
func (p *Packet) Reported() bool { return string(p.Provider) == OTLPProvider }

// OnRoute reports whether the packet came through a tap route to a model provider
// (anthropic, openai, codex, xai or local/<agent>), not from a source that is no route:
// what an agent reported itself, Claude Code's hooks, a transcript read from disk, or a
// packet with no provider.
func (p *Packet) OnRoute() bool {
	if len(p.Provider) == 0 {
		return false
	}
	switch string(p.Provider) {
	case OTLPProvider, HooksRoute, TranscriptProvider:
		return false
	}
	return true
}

// AddHeader keeps a header, its value masked when probe.Secret matches its name. A
// masked value keeps its scheme ("Bearer [masked]"), so the view still says how the
// agent signed in.
func (p *Packet) AddHeader(name, value string) {
	if len(p.Headers) == maxHeaders {
		return
	}
	var h *Header
	p.Headers, h = grow(p.Headers)
	h.Name = appendCut(h.Name[:0], name, maxField)
	h.Value = h.Value[:0]
	if !secretHeader(name) {
		h.Value = appendCut(h.Value, value, maxField)
		return
	}
	if s := scheme(value); s != "" {
		h.Value = append(append(h.Value, s...), ' ')
	}
	h.Value = append(h.Value, jsonmask.Masked...)
}

// knownHeaders are the header names agents and providers send that the tap's tests, the
// RFC and the proxy already name, in the form net/http hands them over (canonical). Each
// is listed with the verdict probe.Secret gives it; TestKnownHeadersAgreeWithSecret holds
// the two together, in every case.
var knownHeaders = [...]string{
	"Content-Type", "Content-Length", "Content-Encoding", "Accept", "Accept-Encoding",
	"User-Agent", "Anthropic-Version", "Anthropic-Beta", "Authorization", "X-Api-Key",
}

// secretHeader is probe.Secret(name), with the names in knownHeaders answered by a switch
// on the exact spelling (no scan, no allocation). Any other spelling or name, a different
// case included, falls back to probe.Secret, so the verdict never differs from it.
func secretHeader(name string) bool {
	switch name {
	case "Content-Type", "Content-Length", "Content-Encoding", "Accept", "Accept-Encoding",
		"User-Agent", "Anthropic-Version", "Anthropic-Beta":
		return false
	case "Authorization", "X-Api-Key":
		return true
	}
	return probe.Secret(name)
}

// scheme is the auth scheme that starts v ("Bearer", "Basic", "AWS4-HMAC-SHA256"), or
// "": a letter, then letters, digits or '-', up to 24 bytes, then a space.
func scheme(v string) string {
	for i := range min(len(v), 25) {
		c := v[i]
		switch {
		case c == ' ':
			if i > 0 {
				return v[:i]
			}
			return ""
		case c|0x20 >= 'a' && c|0x20 <= 'z':
		case i > 0 && (c == '-' || c >= '0' && c <= '9'):
		default:
			return ""
		}
	}
	return ""
}

// Millis is ms milliseconds as a duration, held to 0 up to the longest duration, so a
// negative or huge count from an agent never wraps.
func Millis(ms int64) time.Duration {
	const most = int64(1<<63-1) / int64(time.Millisecond)
	return time.Duration(min(max(ms, 0), most)) * time.Millisecond
}

// SetField sets f to s cut to maxField, reusing f's buffer.
func SetField[T string | []byte](f *[]byte, s T) { *f = appendCut((*f)[:0], s, maxField) }

// AppendField appends s to f, keeping f within maxField.
func AppendField[T string | []byte](f *[]byte, s T) { *f = appendCut(*f, s, maxField) }

// SetBody keeps raw as the packet's body, cleaned: the values of secret-looking JSON
// keys masked (jsonmask), then the text cleaned and cut to MaxBody (redact.Text). It is
// for bodies the person chose to keep, and allocates; the rest of a packet does not.
func (p *Packet) SetBody(raw []byte) {
	if masked, err := jsonmask.Mask(raw); err == nil {
		raw = masked
	}
	s, cut := redact.TextCut(string(raw), MaxBody)
	p.Body, p.BodyCut = append(p.Body[:0], s...), cut
}

// copyTo copies p into dst, reusing dst's buffers.
func (p *Packet) copyTo(dst *Packet) {
	hs := dst.Headers[:0]
	agent, provider, session, model, name, server, call, errb, body := dst.Agent, dst.Provider, dst.Session, dst.Model, dst.Name, dst.Server, dst.CallID, dst.Error, dst.Body
	*dst = *p
	dst.Agent = append(agent[:0], p.Agent...)
	dst.Provider = append(provider[:0], p.Provider...)
	dst.Session = append(session[:0], p.Session...)
	dst.Model = append(model[:0], p.Model...)
	dst.Name = append(name[:0], p.Name...)
	dst.Server = append(server[:0], p.Server...)
	dst.CallID = append(call[:0], p.CallID...)
	dst.Error = append(errb[:0], p.Error...)
	dst.Body = append(body[:0], p.Body...)
	for i := range p.Headers {
		var h *Header
		hs, h = grow(hs)
		h.Name = append(h.Name[:0], p.Headers[i].Name...)
		h.Value = append(h.Value[:0], p.Headers[i].Value...)
	}
	dst.Headers = hs
}

// grow lengthens s by one and gives the new element: the old one past its length when
// the capacity allows, so its buffers serve again and the caller resets what it needs.
func grow[T any](s []T) ([]T, *T) {
	if n := len(s); n < cap(s) {
		s = s[:n+1]
	} else {
		s = append(s, *new(T))
	}
	return s, &s[len(s)-1]
}

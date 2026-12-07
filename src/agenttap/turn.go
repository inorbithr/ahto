package agenttap

import (
	"bytes"
	"encoding/binary"
	"math/bits"
	"strings"
	"unicode/utf8"
)

const (
	// MaxEvent is the largest server-sent event the decoder reads; a larger one is counted
	// in Dropped and skipped, and the stream goes on.
	MaxEvent = 4 << 20

	maxTools = 256       // tool calls kept per turn and tools per request; more are counted only
	maxValue = 256       // bytes kept of a model, stop reason, tool id, name or server
	maxError = 1024      // bytes kept of an error message
	keepCap  = 256 << 10 // buffers above this are dropped on Reset, not kept for the next turn
)

// Format is the wire format of a provider's replies.
type Format uint8

const (
	// FormatAnthropic is the Messages API (Claude).
	FormatAnthropic Format = iota + 1
	// FormatResponses is OpenAI's Responses API (Codex).
	FormatResponses
	// FormatChat is the Chat Completions shape (OpenAI, xAI, local servers).
	FormatChat
)

func (f Format) String() string {
	switch f {
	case FormatAnthropic:
		return "anthropic"
	case FormatResponses:
		return "responses"
	case FormatChat:
		return "chat"
	}
	return "unknown"
}

// ToolCall is one tool the model called in a turn. The arguments are counted, not kept.
type ToolCall struct {
	Index    int     // the content block, output item or tool call index the provider gave it
	ID       []byte  // the provider's call id
	Name     []byte  // the tool's name as the model called it
	Server   []byte  // the MCP server, from the provider's field or the mcp__server__tool name
	Skill    []byte  // the skill a call of SkillTool loads, from its input
	ArgBytes int64   // decoded bytes of the arguments
	args     argHash // the arguments' hash

	input []byte // a streamed SkillTool call's input so far, up to skillInput bytes
}

// SkillTool is the tool Claude Code loads a skill with; its input names the skill.
const SkillTool = "Skill"

// skillInput bounds the streamed input kept to find a skill's name.
const skillInput = 2 * maxValue

// CallKind is the kind of packet a call of the tool name, of the MCP server when it has
// one, is.
func CallKind(name, server []byte) Kind {
	switch {
	case len(server) > 0:
		return KindMCPCall
	case string(name) == SkillTool:
		return KindSkillLoad
	default:
		return KindToolCall
	}
}

// argHash hashes a call's arguments as decode reads them, over the JSON text without the
// whitespace outside strings, so the same arguments hash alike however they were spaced or
// split into deltas. It takes the text 8 bytes at a time: a string's run up to its next
// quote or backslash is found with bytes.IndexByte and mixed in whole words, and only the
// bytes outside strings go one at a time. Only the hash is kept, never the arguments.
type argHash struct {
	sum, word uint64 // mixed words, the bytes not yet a whole word (first byte lowest)
	size      uint64 // bytes hashed
	str, esc  bool   // inside a string, after its backslash
}

const (
	argK1 = 0x9e3779b97f4a7c15
	argK2 = 0xc2b2ae3d27d4eb4f
)

// argMix mixes one 8-byte word into h.
func argMix(h, w uint64) uint64 {
	return bits.RotateLeft64(h^w*argK1, 31) * argK2
}

// Sum is the hash of the arguments read so far, or 0 when none were.
func (a *argHash) Sum() uint64 {
	if a.size == 0 {
		return 0
	}
	h := a.sum
	if a.size&7 != 0 {
		h = argMix(h, a.word)
	}
	h = argMix(h, a.size)
	h ^= h >> 33
	h *= argK2
	h ^= h >> 29
	if h == 0 {
		h = 1
	}
	return h
}

// raw hashes JSON text as it is.
func (a *argHash) raw(v []byte) {
	q := -1 // where the next '"' is at or after i, once looked for
	for i := 0; i < len(v); {
		if a.str && !a.esc {
			if q < i {
				if q = bytes.IndexByte(v[i:], '"'); q < 0 {
					q = len(v)
				} else {
					q += i
				}
			}
			end := q
			if k := bytes.IndexByte(v[i:end], '\\'); k >= 0 {
				end = i + k
			}
			a.add(v[i:end])
			if i = end; i == len(v) {
				return
			}
		}
		a.byte(v[i])
		i++
	}
}

// quoted hashes the JSON text a JSON string value holds, its escapes decoded.
func (a *argHash) quoted(v []byte) {
	s, ok := rawString(v)
	if !ok {
		return
	}
	var buf [utf8.UTFMax]byte
	for len(s) > 0 {
		k := bytes.IndexByte(s, '\\')
		if k < 0 {
			a.raw(s)
			return
		}
		a.raw(s[:k])
		r, w := escape(s[k:])
		if w == 0 {
			a.raw(s[k:])
			return
		}
		a.raw(buf[:utf8.EncodeRune(buf[:], r)])
		s = s[k+w:]
	}
}

// byte hashes one byte of JSON text, keeping track of strings and dropping the whitespace
// outside them.
func (a *argHash) byte(c byte) {
	switch {
	case a.esc:
		a.esc = false
	case a.str:
		a.esc, a.str = c == '\\', c != '"'
	case c == ' ' || c == '\t' || c == '\n' || c == '\r':
		return
	case c == '"':
		a.str = true
	}
	a.put(c)
}

// put adds one byte to the pending word, mixing it in once it is whole.
func (a *argHash) put(c byte) {
	a.word |= uint64(c) << (8 * (a.size & 7))
	if a.size++; a.size&7 == 0 {
		a.sum, a.word = argMix(a.sum, a.word), 0
	}
}

// add hashes a run of a string's bytes, whole words at a time once the pending word is
// full.
func (a *argHash) add(p []byte) {
	for len(p) > 0 && a.size&7 != 0 {
		a.put(p[0])
		p = p[1:]
	}
	for ; len(p) >= 8; p = p[8:] {
		a.sum = argMix(a.sum, binary.LittleEndian.Uint64(p))
		a.size += 8
	}
	for _, c := range p {
		a.put(c)
	}
}

// skill reads the skill's name from a SkillTool call's full input.
func (tc *ToolCall) skill(input []byte) {
	if string(tc.Name) != SkillTool || len(tc.Server) > 0 {
		return
	}
	set(&tc.Skill, member(input, "skill"))
	if !SkillName(tc.Skill) {
		tc.Skill = tc.Skill[:0]
	}
}

// maxSkill is the longest skill name kept: a skill's own name is at most 64 bytes, and a
// plugin's name before it with a colon.
const maxSkill = 128

// SkillName says whether s can be a skill's name: letters, digits, '-', '_', '.' and ':'
// only, at most maxSkill bytes. Anything else a model puts in the input, or an agent in
// its telemetry, is not kept.
func SkillName[T ~string | ~[]byte](s T) bool {
	if len(s) == 0 || len(s) > maxSkill {
		return false
	}
	for i := range len(s) {
		switch c := s[i]; {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', c == '-', c == '_', c == '.', c == ':':
		default:
			return false
		}
	}
	return true
}

// skillDelta adds a streamed piece of a SkillTool call's input and reads the skill's name
// once the input holds all of it. The input is cleared once the name is found; one that
// never gives a name (cut short, or not a skill's name) stays in the buffer, at most
// skillInput bytes, until the call is reused.
func (tc *ToolCall) skillDelta(partial []byte) {
	if len(tc.Skill) > 0 || string(tc.Name) != SkillTool || len(tc.Server) > 0 {
		return
	}
	tc.input = appendString(tc.input, partial, skillInput-len(tc.input))
	tc.skill(tc.input)
	if len(tc.Skill) > 0 {
		clear(tc.input)
		tc.input = tc.input[:0]
	}
}

// Turn is what a decoder read from one reply. The byte slices are the decoder's own and
// stay valid until its next Reset.
type Turn struct {
	Model      []byte
	StopReason []byte // the provider's word for why the reply ended
	Error      []byte // the error the provider sent, when it sent one

	// Token counts as the provider reports them. Anthropic counts InputTokens apart from
	// the cache reads and writes; OpenAI counts the cached tokens within InputTokens.
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64

	Tools []ToolCall

	// Content is set once the reply produced output (text, thinking or a tool call); the
	// gateway reads its first change as the time to first token.
	Content       bool
	TextBytes     int64 // decoded bytes of text output
	ThinkingBytes int64 // decoded bytes of reasoning output
	Bytes         int64 // body bytes read
	Events        int64 // server-sent events read
	Dropped       int64 // events or bodies that could not be read
	Done          bool  // the reply ended the way the format ends one
}

// reset empties the turn and keeps its buffers.
func (t *Turn) reset() {
	*t = Turn{Model: t.Model[:0], StopReason: t.StopReason[:0], Error: t.Error[:0], Tools: t.Tools[:0]}
}

// find returns the tool call with index, or nil.
func (t *Turn) find(index int) *ToolCall {
	for i := len(t.Tools) - 1; i >= 0; i-- {
		if t.Tools[i].Index == index {
			return &t.Tools[i]
		}
	}
	return nil
}

// tool returns the tool call with index, adding it when new; nil past maxTools.
func (t *Turn) tool(index int) *ToolCall {
	if tc := t.find(index); tc != nil {
		return tc
	}
	if len(t.Tools) >= maxTools {
		return nil
	}
	var tc *ToolCall
	t.Tools, tc = grow(t.Tools)
	*tc = ToolCall{Index: index, ID: tc.ID[:0], Name: tc.Name[:0], Server: tc.Server[:0], Skill: tc.Skill[:0], input: tc.input[:0]}
	return tc
}

// set takes the raw JSON values of the call's id, name and server; each is kept only when
// it is a non-empty string. Without a server, one is read from an mcp__server__tool name.
func (tc *ToolCall) set(id, name, server []byte) {
	set(&tc.ID, id)
	set(&tc.Server, server)
	set(&tc.Name, name)
	if len(tc.Server) == 0 {
		if s, _, ok := SplitMCPName(tc.Name); ok {
			tc.Server = append(tc.Server, s...)
		}
	}
}

// An agent names an MCP tool MCPPrefix, the server, MCPSep, then the tool:
// mcp__<server>__<tool>. SetMCPName writes that name and SplitMCPName reads it.
const (
	MCPPrefix = "mcp__"
	MCPSep    = "__"
)

var (
	mcpPrefix = []byte(MCPPrefix)
	mcpSep    = []byte(MCPSep)
)

// SetMCPName sets f to the name agents give tool of MCP server server,
// mcp__<server>__<tool>, keeping f within maxField. It does not allocate once f has room.
func SetMCPName(f *[]byte, server, tool string) {
	SetField(f, MCPPrefix)
	AppendField(f, server)
	AppendField(f, MCPSep)
	AppendField(f, tool)
}

// MCPServer gives the MCP server a tool namespace names, bare (docs) or prefixed
// (mcp__docs, mcp__docs__): the namespace without MCPPrefix and a trailing MCPSep.
// It is empty for a namespace that is only the prefix. It does not allocate.
func MCPServer(namespace string) string {
	return strings.TrimSuffix(strings.TrimPrefix(namespace, MCPPrefix), MCPSep)
}

// SplitMCPName splits a tool name an agent gives an MCP tool, mcp__<server>__<tool>, into
// the server and the tool; ok is false for any other name.
func SplitMCPName(name []byte) (server, tool []byte, ok bool) {
	if !bytes.HasPrefix(name, mcpPrefix) {
		return nil, nil, false
	}
	rest := name[len(mcpPrefix):]
	i := bytes.Index(rest, mcpSep)
	if i <= 0 || i+len(mcpSep) >= len(rest) {
		return nil, nil, false
	}
	return rest[:i], rest[i+len(mcpSep):], true
}

// usage reads a usage object in any of the three formats.
func (t *Turn) usage(v []byte) {
	m, _ := object(v)
	for {
		k, val, ok := m.next()
		if !ok {
			return
		}
		var dst *int64
		switch string(k) {
		case "input_tokens", "prompt_tokens":
			dst = &t.InputTokens
		case "output_tokens", "completion_tokens":
			dst = &t.OutputTokens
		case "cache_read_input_tokens":
			dst = &t.CacheReadTokens
		case "cache_creation_input_tokens":
			dst = &t.CacheWriteTokens
		case "input_tokens_details", "prompt_tokens_details":
			if n, ok := number(member(val, "cached_tokens")); ok {
				t.CacheReadTokens = n
			}
			continue
		default:
			continue
		}
		if n, ok := number(val); ok {
			*dst = n
		}
	}
}

// setError keeps an error value: a string, or an object's message, else its type, else
// its code. An error value nested under "error" is read through.
func (t *Turn) setError(v []byte) {
	if e := member(v, "error"); e != nil {
		v = e
	}
	if _, ok := rawString(v); !ok {
		var msg, typ, code []byte
		m, _ := object(v)
		for {
			k, val, ok := m.next()
			if !ok {
				break
			}
			switch string(k) {
			case "message":
				msg = val
			case "type":
				typ = val
			case "code":
				code = val
			}
		}
		switch {
		case len(str(msg)) > 0:
			v = msg
		case len(str(typ)) > 0:
			v = typ
		default:
			v = code
		}
	}
	if len(str(v)) > 0 {
		t.Error = appendString(t.Error[:0], v, maxError)
	}
}

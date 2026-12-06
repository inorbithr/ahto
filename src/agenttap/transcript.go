package agenttap

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"
)

// TranscriptProvider is the provider of the packets `ahto agent tap --backfill` posts
// from an agent's own session files. It is also the name of the tap route they are
// posted to, /tap/transcript/packets, so no Route may take it.
const TranscriptProvider = "transcript"

// transcriptPath is where the packets are posted, under the route.
const transcriptPath = "/packets"

// TranscriptURL is where the CLI posts a backfill's packets to the tap at addr.
func TranscriptURL(addr string) string {
	return "http://" + addr + "/tap/" + TranscriptProvider + transcriptPath
}

// maxWireLine is the longest line of a post the tap reads; the CLI writes lines of a few
// hundred bytes, so a longer one is not ours and is skipped.
const maxWireLine = 64 << 10

// WireLine is one packet as a backfill posts it: one JSON object per line. It holds the
// kept fields only, so a post has nowhere to carry a prompt, a reply, a tool's input or
// output or an error's text: a failure is a flag, and the server writes ToolFailed.
type WireLine struct {
	Agent   string `json:"agent"`
	Session string `json:"session"`
	Turn    uint64 `json:"turn"`
	Kind    string `json:"kind"`
	Time    string `json:"ts,omitempty"`
	Model   string `json:"model,omitempty"`
	Name    string `json:"name,omitempty"`
	Server  string `json:"server,omitempty"`
	CallID  string `json:"call_id,omitempty"`
	Args    string `json:"args,omitempty"` // ArgsHash in hex
	Bytes   int64  `json:"bytes,omitempty"`
	Failed  bool   `json:"failed,omitempty"`
	In      int64  `json:"in,omitempty"`
	Out     int64  `json:"out,omitempty"`
	CacheR  int64  `json:"cache_read,omitempty"`
	CacheW  int64  `json:"cache_write,omitempty"`
}

// AppendWire appends p as a line of a backfill post, newline included.
func (p *Packet) AppendWire(dst []byte) []byte {
	w := WireLine{
		Agent: string(p.Agent), Session: string(p.Session), Turn: p.Turn, Kind: p.Kind.String(),
		Model: string(p.Model), Name: string(p.Name), Server: string(p.Server), CallID: string(p.CallID),
		Bytes: p.Bytes, Failed: len(p.Error) > 0, In: p.InputTokens, Out: p.OutputTokens,
		CacheR: p.CacheReadTokens, CacheW: p.CacheWriteTokens,
	}
	if !p.Time.IsZero() {
		w.Time = p.Time.UTC().Format(time.RFC3339Nano)
	}
	if p.ArgsHash != 0 {
		w.Args = strconv.FormatUint(p.ArgsHash, 16)
	}
	b, _ := json.Marshal(w) //nolint:errchkjson // plain strings and numbers
	return append(append(dst, b...), '\n')
}

// serveTranscript records the packets a backfill posts. The tap listens on loopback only,
// and a post from a page carries an Origin header and is refused. The body is bounded
// like a hook's (MaxHook). A line the tap cannot read, or that names a kind a backfill
// does not make, is skipped and counted; the reply says how many it took and skipped.
func (t *Tap) serveTranscript(w http.ResponseWriter, req *http.Request, path string) {
	switch {
	case path != transcriptPath:
		http.NotFound(w, req)
		return
	case req.Method != http.MethodPost:
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "agenttap: transcripts are posted", http.StatusMethodNotAllowed)
		return
	case req.Header.Get("Origin") != "":
		http.Error(w, "agenttap: transcripts come from the CLI, not a page", http.StatusForbidden)
		return
	case req.ContentLength > MaxHook:
		http.Error(w, "agenttap: transcript body too large", http.StatusRequestEntityTooLarge)
		return
	}
	h := t.hooks.Get().(*hook)
	defer t.putHook(h)
	if err := h.read(req.Body); err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, errHookSize) {
			code = http.StatusRequestEntityTooLarge
		}
		http.Error(w, "agenttap: transcript body unreadable", code)
		return
	}
	var taken, skipped int
	for rest := h.body; len(rest) > 0; {
		line := rest
		if i := bytes.IndexByte(rest, '\n'); i >= 0 {
			line, rest = rest[:i], rest[i+1:]
		} else {
			rest = nil
		}
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		if len(line) <= maxWireLine && readWire(&h.pkt, line) {
			t.ring.Push(&h.pkt)
			taken++
		} else {
			skipped++
		}
	}
	reply := strconv.AppendInt(append(strconv.AppendInt(append(make([]byte, 0, 48), `{"packets":`...), int64(taken), 10), `,"skipped":`...), int64(skipped), 10)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(append(reply, '}', '\n'))
}

// readWire reads one line of a backfill post into p, and says whether it is a packet the
// tap takes: an agent it names (claude or codex), a session, and one of the kinds a
// transcript holds. The provider is always TranscriptProvider, whatever the line says.
func readWire(p *Packet, line []byte) bool {
	m, ok := object(line)
	if !ok {
		return false
	}
	p.Reset()
	var ts []byte
	for k, v, ok := m.next(); ok; k, v, ok = m.next() {
		switch string(k) {
		case "agent":
			p.Agent = appendString(p.Agent[:0], v, maxValue)
		case "session":
			p.Session = appendString(p.Session[:0], v, maxField)
		case "turn":
			if n, ok := number(v); ok && n >= 0 {
				p.Turn = uint64(n)
			}
		case "kind":
			p.Kind = ParseKind(string(str(v)))
		case "ts":
			ts = str(v)
		case "model":
			set(&p.Model, v)
		case "name":
			set(&p.Name, v)
		case "server":
			set(&p.Server, v)
		case "call_id":
			set(&p.CallID, v)
		case "args":
			p.ArgsHash, _ = strconv.ParseUint(string(str(v)), 16, 64)
		case "bytes":
			p.Bytes, _ = number(v)
		case "failed":
			if string(v) == "true" {
				SetField(&p.Error, ToolFailed)
			}
		case "in":
			p.InputTokens, _ = number(v)
		case "out":
			p.OutputTokens, _ = number(v)
		case "cache_read":
			p.CacheReadTokens, _ = number(v)
		case "cache_write":
			p.CacheWriteTokens, _ = number(v)
		}
	}
	if m.bad || len(p.Session) == 0 || (string(p.Agent) != "claude" && string(p.Agent) != "codex") {
		return false
	}
	switch p.Kind {
	case KindModelResponse, KindToolCall, KindMCPCall:
		p.Dir = DirIn
	case KindSkillLoad:
		if !SkillName(p.Name) {
			return false
		}
		p.Dir = DirIn
	case KindToolResult:
		p.Dir = DirOut
	default:
		return false
	}
	if p.Time.UnmarshalText(ts) != nil {
		p.Time = time.Now()
	}
	SetField(&p.Provider, TranscriptProvider)
	return true
}

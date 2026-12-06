package agenttap

import (
	"github.com/inorbithr/ahto/src/internal/loopback"
	"net/http"
	"time"
)

// HooksRoute is the route Claude Code's HTTP hooks post to, /tap/hooks/claude. No model
// provider is behind it, so no Route may take its name.
const HooksRoute = "hooks"

// OTLPProvider is the provider of the packets an agent reports itself over OpenTelemetry,
// to the OTLP receiver in ahto serve. No route may take its name either.
const OTLPProvider = "otlp"

// MaxHook is the most of a hook's body the tap reads; a longer body is refused.
const MaxHook = 1 << 20

// Claude Code's hook events the tap records: a tool's run, and its failure.
const (
	hookDone   = "PostToolUse"
	hookFailed = "PostToolUseFailure"
)

// tapIntake is the guard of a post the tap takes from a local client, never a page: a hook
// (Claude Code posts it) or a transcript (the CLI does), both bounded by MaxHook. The texts
// are what each route has always answered.
func tapIntake(posted, page, large, unreadable string) loopback.Intake {
	return loopback.Intake{Method: http.MethodPost, Page: true, Limit: MaxHook,
		Say: loopback.Say{Method: posted, Page: page, Large: large, Unreadable: unreadable}}
}

var hookIntake = tapIntake("agenttap: hooks are posted", "agenttap: hooks come from the agent, not a page",
	"agenttap: hook body too large", "agenttap: hook body unreadable")

// hook is one hook post as the tap reads it. It is pooled, so reading a post allocates
// nothing once the pool is warm.
type hook struct {
	body []byte
	pkt  Packet
}

// serveHook records a Claude Code PostToolUse or PostToolUseFailure hook as a tool
// result: the tool, its call id, its MCP server, how long it ran, the size of what it
// returned and whether it failed. What the tool was given and what it returned are never kept. The
// result belongs to the session's last turn, the one whose reply asked for the tool.
//
// Claude Code reads an empty 2xx reply as success and anything else as a non-blocking
// error, so the reply never changes what the agent does. A post from a browser page
// carries an Origin header, which Claude Code never sends, and is refused.
func (t *Tap) serveHook(w http.ResponseWriter, req *http.Request, path string) {
	if path != "/claude" {
		http.NotFound(w, req)
		return
	}
	h := t.hooks.Get().(*hook)
	defer t.putHook(h)
	var ok bool
	if h.body, ok = hookIntake.Body(w, req, h.body); !ok {
		return
	}
	m, ok := object(h.body)
	if !ok {
		http.Error(w, "agenttap: hook body is not a JSON object", http.StatusBadRequest)
		return
	}
	p := &h.pkt
	p.Reset()
	event := 0 // 1 a run, 2 a failure, 0 any other event
	for k, v, ok := m.next(); ok; k, v, ok = m.next() {
		switch string(k) {
		case "session_id":
			p.Session = appendString(p.Session[:0], v, maxField)
		case "hook_event_name":
			switch string(str(v)) {
			case hookDone:
				event = 1
			case hookFailed:
				event = 2
			}
		case "tool_name":
			set(&p.Name, v)
		case "tool_use_id":
			set(&p.CallID, v)
		case "mcp_server":
			set(&p.Server, member(v, "name"))
		case "duration_ms":
			if ms, ok := number(v); ok {
				p.Latency = Millis(ms)
			}
		case "tool_response":
			p.Bytes = int64(len(v))
		}
	}
	if m.bad { // the body is not JSON, or it ends before the object does
		http.Error(w, "agenttap: hook body is not a JSON object", http.StatusBadRequest)
		return
	}
	if event == 0 { // another event posted to the tap: nothing to record
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if len(p.Server) == 0 {
		if s, _, ok := SplitMCPName(p.Name); ok {
			p.Server = append(p.Server, s...)
		}
	}
	if event == 2 {
		SetField(&p.Error, ToolFailed)
	}
	p.Time, p.Kind, p.Dir = time.Now(), KindToolResult, DirOut
	p.Turn = t.lastTurn(p.Session)
	SetField(&p.Agent, "claude")
	SetField(&p.Provider, HooksRoute)
	t.ring.Push(p)
	w.WriteHeader(http.StatusNoContent)
}

// putHook returns h to the pool, letting go of a large body.
func (t *Tap) putHook(h *hook) {
	h.body = keep(h.body)
	t.hooks.Put(h)
}

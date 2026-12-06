package debug

import (
	"cmp"
	"sync"
	"time"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"

	"github.com/inorbithr/ahto/src/agenttap"
)

// Claude Code reports hook runs and MCP server connections as OpenTelemetry log events
// (code.claude.com/docs/en/monitoring-usage, checked 2026-12-06). The agent tap cannot
// see either in the traffic, so the loopback OTLP receiver hands them to the tap's ring
// as packets. Only the known keys below are read: the event's identity attributes
// (user.email, user.account_uuid, organization.id) never reach a packet, and server_name
// and error come only when the person switched tool details on, which ahto never does.

// claudeService is the service.name prefix of Claude Code's export ("claude-code",
// "claude-code-desktop").
const claudeService = "claude-code"

// SetTap makes the store hand Claude Code's hook and MCP connection events to r, the
// agent tap's ring; nil stops it.
func (st *Store) SetTap(r *agenttap.Ring) { st.tap.Store(r) }

// claudeEvent is the tap kind of a Claude Code log event, 0 for one the tap does not show.
func claudeEvent(l *logspb.LogRecord) agenttap.Kind {
	name := l.GetEventName()
	if name == "" {
		for _, kv := range l.GetAttributes() {
			if kv.GetKey() == "event.name" {
				name = kv.GetValue().GetStringValue()
				break
			}
		}
	}
	const prefix = "claude_code."
	if len(name) > len(prefix) && name[:len(prefix)] == prefix {
		name = name[len(prefix):]
	}
	switch name {
	case "hook_execution_complete":
		return agenttap.KindHook
	case "mcp_server_connection":
		return agenttap.KindMCPConnect
	}
	return 0
}

// packets are scratch packets for pushClaude: the ring copies what it is given.
var packets = sync.Pool{New: func() any { return new(agenttap.Packet) }}

// pushClaude pushes event l of kind k to r. It does not allocate once the pool is warm.
func (st *Store) pushClaude(r *agenttap.Ring, k agenttap.Kind, l *logspb.LogRecord) {
	p, _ := packets.Get().(*agenttap.Packet)
	if p == nil {
		p = new(agenttap.Packet)
	}
	p.Reset()
	p.Kind, p.Dir = k, agenttap.DirOut
	agenttap.SetField(&p.Agent, "claude")
	agenttap.SetField(&p.Provider, "otlp")
	switch t := l.GetTimeUnixNano(); {
	case t != 0:
		p.Time = time.Unix(0, int64(t)) //nolint:gosec // a time in nanoseconds since 1970 fits
	case l.GetObservedTimeUnixNano() != 0:
		p.Time = time.Unix(0, int64(l.GetObservedTimeUnixNano())) //nolint:gosec // as above
	default:
		p.Time = st.now()
	}
	var hook, event, status, server, plugin, code string
	var hooks, success, blocking, failed, cancelled int64
	for _, kv := range l.GetAttributes() {
		v := kv.GetValue()
		switch kv.GetKey() {
		case "session.id":
			agenttap.SetField(&p.Session, v.GetStringValue())
		case "hook_name":
			hook = v.GetStringValue()
		case "hook_event":
			event = v.GetStringValue()
		case "num_hooks":
			hooks = intValue(v)
		case "num_success":
			success = intValue(v)
		case "num_blocking":
			blocking = intValue(v)
		case "num_non_blocking_error":
			failed = intValue(v)
		case "num_cancelled":
			cancelled = intValue(v)
		case "total_duration_ms", "duration_ms":
			p.Latency = time.Duration(intValue(v)) * time.Millisecond
		case "status":
			status = v.GetStringValue()
		case "server_name":
			server = v.GetStringValue()
		case "plugin.name":
			plugin = v.GetStringValue()
		case "error_code":
			code = v.GetStringValue()
		}
	}
	if k == agenttap.KindHook {
		agenttap.SetField(&p.Name, cmp.Or(hook, event))
		switch {
		case failed > 0:
			agenttap.SetField(&p.Error, "error")
		case cancelled > 0:
			agenttap.SetField(&p.Error, "cancelled")
		case blocking > 0:
			agenttap.SetField(&p.Error, "blocked")
		case success < hooks:
			agenttap.SetField(&p.Error, "error")
		}
	} else {
		agenttap.SetField(&p.Name, status)
		agenttap.SetField(&p.Server, cmp.Or(server, plugin))
		switch {
		case code != "":
			agenttap.SetField(&p.Error, code)
		case status == "failed":
			agenttap.SetField(&p.Error, "failed")
		}
	}
	r.Push(p)
	packets.Put(p)
}

// intValue is v as a whole number, from an int, a double or decimal digits; 0 otherwise.
// The event's attribute types are not documented, so all three are read.
func intValue(v *commonpb.AnyValue) int64 {
	switch x := v.GetValue().(type) {
	case *commonpb.AnyValue_IntValue:
		return x.IntValue
	case *commonpb.AnyValue_DoubleValue:
		if x.DoubleValue >= 0 && x.DoubleValue < 1<<62 {
			return int64(x.DoubleValue)
		}
	case *commonpb.AnyValue_StringValue:
		var n int64
		for i := 0; i < len(x.StringValue); i++ {
			c := x.StringValue[i]
			if c < '0' || c > '9' || n > (1<<62)/10 {
				return 0
			}
			n = n*10 + int64(c-'0')
		}
		return n
	}
	return 0
}

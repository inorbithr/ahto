package debug

import (
	"cmp"
	"strings"
	"sync"
	"time"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"

	"github.com/inorbithr/ahto/src/agenttap"
)

// Claude Code reports hook runs, MCP server connections, tool results and skill loads as
// OpenTelemetry log events (code.claude.com/docs/en/monitoring-usage, checked 2026-12-06).
// The agent tap cannot see the first two in the traffic, a result it reads off the next
// request has no latency, and a skill can load without a call of the Skill tool (a slash
// command), so the loopback OTLP receiver hands all four to the tap's ring as packets.
// Only the known keys below are read: the event's identity attributes (user.email,
// user.account_uuid, organization.id) never reach a packet, and server_name and error
// come only when the person switched tool details on, which ahto never does. Of a tool
// result only the tool, its tool_use_id, how long it ran, whether it worked and the size
// of what it returned are read; its input and error text are never read. Of a skill load
// only skill.name is read, and kept only when it is a real name: Claude Code sends
// "custom_skill" for a user's or a plugin's skill unless tool details are on.
//
// Codex reports each tool run as a codex.tool_result event on its trace export
// (openai/codex, codex-rs/otel, checked 2026-12-06); `ahto tap codex` points the trace
// export at the loopback receiver. The event goes to the tap and is not stored, since it
// carries the tool's arguments and output. The event's trace-safe fields give the tool,
// its call id, how long it ran, whether it failed and the size of what it returned. Its
// arguments and output, and the identity fields (user.email, user.account_id,
// auth_mode), are never read.
//
// Codex logs a codex.skill_invocation event only to its log export (codex-rs/otel,
// skill_invocation.rs), so `ahto tap codex` points that export at the receiver too. Of
// the log records only that one becomes a packet, a skill load named by skill.name in
// the conversation conversation.id; every other Codex log record, a tool result
// included (the trace export counts it), is dropped, not stored, so that the identity
// fields stay out of the log store.

// claudeService is the service.name prefix of Claude Code's export ("claude-code",
// "claude-code-desktop").
const claudeService = "claude-code"

// claudeSkillPlaceholder is the skill.name Claude Code sends for a user's or a plugin's
// skill unless tool details are on; it names no skill, so it is not kept.
const claudeSkillPlaceholder = "custom_skill"

// codexService is the service.name prefix of Codex's export ("codex_cli_rs" by default).
const codexService = "codex"

// SetTap makes the store hand Claude Code's hook, MCP connection, tool result and skill events
// and Codex's tool results and skill loads to r, the agent tap's ring; nil stops it.
func (st *Store) SetTap(r *agenttap.Ring) { st.tap.Store(r) }

// eventName is the name of an event, without the service prefix (claude_code., codex.),
// read from name (a record's EventName or a span event's name) or from the event.name
// attribute, whichever carries the prefix; prefixed says one did. Without one it is the
// first name that is set, as is. The attributes are scanned only when name has no
// prefix, so the common case reads no attribute. It does not allocate.
func eventName(name string, attrs []*commonpb.KeyValue, prefix string) (event string, prefixed bool) {
	if rest, ok := strings.CutPrefix(name, prefix); ok && rest != "" {
		return rest, true
	}
	for _, kv := range attrs {
		if kv.GetKey() == "event.name" {
			attr := kv.GetValue().GetStringValue()
			if rest, ok := strings.CutPrefix(attr, prefix); ok && rest != "" {
				return rest, true
			}
			return cmp.Or(name, attr), false
		}
	}
	return name, false
}

// claudeEvent is the tap kind of a Claude Code log event, 0 for one the tap does not show.
func claudeEvent(l *logspb.LogRecord) agenttap.Kind {
	name, _ := eventName(l.GetEventName(), l.GetAttributes(), "claude_code.")
	switch name {
	case "hook_execution_complete":
		return agenttap.KindHook
	case "mcp_server_connection":
		return agenttap.KindMCPConnect
	case "tool_result":
		return agenttap.KindToolResult
	case "skill_activated":
		return agenttap.KindSkillLoad
	}
	return 0
}

// packets are scratch packets for the pushes: the ring copies what it is given.
var packets = sync.Pool{New: func() any { return new(agenttap.Packet) }}

// packet is a reset scratch packet of kind k from agent, at the first nonzero of times
// (nanoseconds since 1970), else now. push returns it to the pool.
func (st *Store) packet(k agenttap.Kind, agent string, times ...uint64) *agenttap.Packet {
	p, _ := packets.Get().(*agenttap.Packet)
	if p == nil {
		p = new(agenttap.Packet)
	}
	p.Reset()
	p.Kind, p.Dir = k, agenttap.DirOut
	agenttap.SetField(&p.Agent, agent)
	agenttap.SetField(&p.Provider, agenttap.OTLPProvider)
	p.Time = time.Time{}
	for _, t := range times {
		if t != 0 {
			p.Time = time.Unix(0, int64(t)) //nolint:gosec // a time in nanoseconds since 1970 fits
			break
		}
	}
	if p.Time.IsZero() {
		p.Time = st.now()
	}
	return p
}

// pushEvent pushes p to r and returns it to the pool.
func pushEvent(r *agenttap.Ring, p *agenttap.Packet) {
	r.Push(p)
	packets.Put(p)
}

// pushClaude pushes event l of kind k to r. It does not allocate once the pool is warm.
func (st *Store) pushClaude(r *agenttap.Ring, k agenttap.Kind, l *logspb.LogRecord) {
	if k == agenttap.KindSkillLoad { // its own decoder keeps the attribute loop below lean
		st.pushSkill(r, l, "claude", "session.id")
		return
	}
	p := st.packet(k, "claude", l.GetTimeUnixNano(), l.GetObservedTimeUnixNano())
	var hook, event, status, server, plugin, code, tool string
	var hooks, success, blocking, failed, cancelled int64
	var toolFailed bool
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
			p.Latency = agenttap.Millis(intValue(v))
		case "status":
			status = v.GetStringValue()
		case "server_name":
			server = v.GetStringValue()
		case "plugin.name":
			plugin = v.GetStringValue()
		case "error_code":
			code = v.GetStringValue()
		case "tool_name":
			tool = v.GetStringValue()
		case "tool_use_id":
			agenttap.SetField(&p.CallID, v.GetStringValue())
		case "success":
			toolFailed = isFalse(v)
		case "tool_result_size_bytes":
			p.Bytes = intValue(v)
		}
	}
	switch k {
	case agenttap.KindToolResult: // an MCP tool is already named mcp__<server>__<tool>
		agenttap.SetField(&p.Name, tool)
		if s, _, ok := agenttap.SplitMCPName(p.Name); ok {
			p.Server = append(p.Server[:0], s...)
		}
		if toolFailed {
			agenttap.SetField(&p.Error, agenttap.ToolFailed)
		}
	case agenttap.KindHook:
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
	default:
		agenttap.SetField(&p.Name, status)
		agenttap.SetField(&p.Server, cmp.Or(server, plugin))
		switch {
		case code != "":
			agenttap.SetField(&p.Error, code)
		case status == "failed":
			agenttap.SetField(&p.Error, "failed")
		}
	}
	pushEvent(r, p)
}

// codexToolResult reports whether an event named name with attributes attrs is Codex's
// codex.tool_result: a span event, named by its own name or its event.name attribute.
func codexToolResult(name string, attrs []*commonpb.KeyValue) bool {
	e, ok := eventName(name, attrs, "codex.")
	return ok && e == "tool_result"
}

// codexSkillInvocation reports whether log record l is Codex's codex.skill_invocation.
func codexSkillInvocation(l *logspb.LogRecord) bool {
	e, ok := eventName(l.GetEventName(), l.GetAttributes(), "codex.")
	return ok && e == "skill_invocation"
}

// pushSkill pushes skill load log record l of agent ("claude" or "codex") to r. Only the
// attribute sessionKey (Claude Code's session.id, Codex's conversation.id) and skill.name
// are read, and the name is kept only when it is a real one: SkillName accepts it and it
// is not Claude Code's placeholder. The record also carries identity fields (user.email,
// user.id, user.account_id, auth_mode), which never reach a packet. It does not allocate
// once the pool is warm.
func (st *Store) pushSkill(r *agenttap.Ring, l *logspb.LogRecord, agent, sessionKey string) {
	p := st.packet(agenttap.KindSkillLoad, agent, l.GetTimeUnixNano(), l.GetObservedTimeUnixNano())
	for _, kv := range l.GetAttributes() {
		switch kv.GetKey() {
		case sessionKey:
			agenttap.SetField(&p.Session, kv.GetValue().GetStringValue())
		case "skill.name":
			if n := kv.GetValue().GetStringValue(); n != claudeSkillPlaceholder && agenttap.SkillName(n) {
				agenttap.SetField(&p.Name, n)
			}
		}
	}
	pushEvent(r, p)
}

// pushCodex pushes Codex's tool result event, at times (the first that is set) with
// attributes attrs, to r as a tool result. The event comes from a span or a log record.
// An MCP tool is named as Claude names it, mcp__<server>__<tool>, its server taken from
// the namespace, bare (docs) or prefixed (mcp__docs__); a namespace that is only the
// prefix names no server. Another namespace comes before the tool, joined by "__"
// unless it already ends in it. It does not allocate once the pool is warm.
func (st *Store) pushCodex(r *agenttap.Ring, attrs []*commonpb.KeyValue, times ...uint64) {
	p := st.packet(agenttap.KindToolResult, "codex", times...)
	var name, namespace string
	var mcp bool
	for _, kv := range attrs {
		v := kv.GetValue()
		switch kv.GetKey() {
		case "conversation.id":
			agenttap.SetField(&p.Session, v.GetStringValue())
		case "model":
			agenttap.SetField(&p.Model, v.GetStringValue())
		case "tool_name":
			name = v.GetStringValue()
		case "tool_namespace":
			namespace = v.GetStringValue()
		case "call_id":
			agenttap.SetField(&p.CallID, v.GetStringValue())
		case "duration_ms":
			p.Latency = agenttap.Millis(intValue(v))
		case "success":
			if isFalse(v) {
				agenttap.SetField(&p.Error, agenttap.ToolFailed)
			}
		case "output_length":
			p.Bytes = intValue(v)
		case "mcp_tool":
			mcp = mcp || v.GetBoolValue()
		case "tool_origin":
			mcp = mcp || v.GetStringValue() == "mcp"
		}
	}
	server := agenttap.MCPServer(namespace)
	switch {
	case namespace == "functions" || namespace == "" || mcp && server == "":
		agenttap.SetField(&p.Name, name)
	case mcp: // bare (docs) or prefixed (mcp__docs, mcp__docs__): named as Claude names it
		agenttap.SetMCPName(&p.Name, server, name)
		agenttap.SetField(&p.Server, server)
	case strings.HasSuffix(namespace, agenttap.MCPSep):
		agenttap.SetField(&p.Name, namespace)
		agenttap.AppendField(&p.Name, name)
	default: // another namespace: kept apart from the tool by the same separator
		agenttap.SetField(&p.Name, namespace)
		agenttap.AppendField(&p.Name, agenttap.MCPSep)
		agenttap.AppendField(&p.Name, name)
	}
	pushEvent(r, p)
}

// isFalse reports whether v is false, as a boolean or as the string "false". A tool
// result's success attribute is documented as true or false, not as a type, so both
// forms are read, by the Claude Code and the Codex decoders alike.
func isFalse(v *commonpb.AnyValue) bool {
	switch x := v.GetValue().(type) {
	case *commonpb.AnyValue_BoolValue:
		return !x.BoolValue
	case *commonpb.AnyValue_StringValue:
		return x.StringValue == "false"
	}
	return false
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

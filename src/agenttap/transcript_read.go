package agenttap

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"sync"
	"time"
)

// Backfill reads an agent's own session file, one JSON line at a time, and makes the
// tap packets of what it holds. It runs in the CLI, on request (`ahto agent tap
// --backfill`); the server never reads a file. It keeps the model, the tokens, each
// tool, MCP and skill call with its call id, name and a hash of its arguments, and each
// result with its call id, its size and whether it failed. A prompt, a reply, a tool's
// input, a tool's output and an error's text are never read into a field: the readers
// decode only the members they name, and ignore every other.
//
// Both formats are the agents' own, not documented as a contract (atlas/rfc/0045,
// "Transcript backfill"), so a line that does not read as an object, or is longer than
// MaxTranscriptLine, is skipped and counted, never fatal.

// MaxTranscriptLine is the longest line of a session file a backfill reads; a longer one
// is skipped, and the read goes on with the next.
const MaxTranscriptLine = 4 << 20

// BackfillStats counts what a backfill read: the lines, the packets they made and the
// lines skipped (too long, or not a JSON object).
type BackfillStats struct{ Lines, Packets, Skipped int }

// Backfill turns the lines of one session file into packets. Feed it Line per line, then
// Flush. It reuses its buffers, so a line allocates nothing once they are grown. The
// packet passed to emit is reused: copy what is kept.
type Backfill struct {
	claude  bool
	emit    func(*Packet)
	session []byte
	stats   BackfillStats
	pkt     Packet
	ts      time.Time // the line's time

	turn    uint64 // the exchanges seen: the last reply's number
	model   []byte
	tu      Turn // the tokens of the reply being read
	calls   []ToolCall
	prev    []ToolCall // the calls of the last reply flushed: the results answer them
	pending bool       // a reply or calls wait for Flush
	resp    bool       // the pending reply was not emitted yet
	server  []byte     // a Codex namespace's server, as a JSON string
	cur     []byte     // Claude's message id of the reply being read
	last    uint64     // Codex's total_tokens at the last token_count
	started time.Time  // when the reply being read began
}

// NewBackfill starts a read of a Claude Code transcript (claude is true) or a Codex
// rollout for the session, sending each packet to emit.
func NewBackfill(claude bool, session string, emit func(*Packet)) *Backfill {
	return &Backfill{claude: claude, session: []byte(session), emit: emit}
}

// Stats says what has been read so far.
func (b *Backfill) Stats() BackfillStats { return b.stats }

// Read reads every line of r, then flushes. It skips a line longer than
// MaxTranscriptLine.
func (b *Backfill) Read(r io.Reader) error {
	br := readers.Get().(*bufio.Reader) //nolint:forcetypeassert // the pool holds only readers
	defer readers.Put(br)
	br.Reset(r)
	for {
		l, err := br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) { // too long: drop the rest of it
			b.stats.Skipped++
			for errors.Is(err, bufio.ErrBufferFull) {
				_, err = br.ReadSlice('\n')
			}
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return err
			}
			continue
		}
		if len(l) > 0 {
			b.Line(l)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
	}
	b.Flush()
	return nil
}

var localShell = []byte(`"local_shell"`)

var readers = sync.Pool{New: func() any { return bufio.NewReaderSize(nil, MaxTranscriptLine) }}

// Line reads one line of the file.
func (b *Backfill) Line(line []byte) {
	if len(bytes.TrimSpace(line)) == 0 {
		return
	}
	b.stats.Lines++
	m, ok := object(line)
	if !ok {
		b.stats.Skipped++
		return
	}
	if b.claude {
		b.claudeLine(m)
	} else {
		b.codexLine(m)
	}
}

// Flush emits the reply and calls still waiting for the next line.
func (b *Backfill) Flush() {
	if !b.pending {
		return
	}
	b.pending = false
	if b.resp {
		p := b.packet(KindModelResponse, DirIn, b.started)
		p.InputTokens, p.OutputTokens = b.tu.InputTokens, b.tu.OutputTokens
		p.CacheReadTokens, p.CacheWriteTokens = b.tu.CacheReadTokens, b.tu.CacheWriteTokens
		SetField(&p.Model, b.model)
		b.send(p)
		b.resp = false
	}
	for i := range b.calls {
		p := b.packet(KindToolCall, DirIn, b.started)
		SetField(&p.Model, b.model)
		p.setCall(&b.calls[i])
		b.send(p)
	}
	b.calls, b.prev = b.prev[:0], b.calls
}

// setTime reads a line's timestamp; a missing one is the zero time, which the tap fills
// in with its own clock. A line with no timestamp makes no error value to allocate.
func (b *Backfill) setTime(ts []byte) {
	if len(ts) == 0 || b.ts.UnmarshalText(ts) != nil {
		b.ts = time.Time{}
	}
}

func (b *Backfill) send(p *Packet) {
	b.stats.Packets++
	b.emit(p)
}

// packet readies the packet every record shares.
func (b *Backfill) packet(k Kind, d Dir, at time.Time) *Packet {
	p := &b.pkt
	p.Reset()
	p.Kind, p.Dir, p.Turn, p.Time = k, d, b.turn, at
	if b.claude {
		SetField(&p.Agent, "claude")
	} else {
		SetField(&p.Agent, "codex")
	}
	SetField(&p.Provider, TranscriptProvider)
	SetField(&p.Session, b.session)
	return p
}

// call adds the call a reply made, the arguments hashed as the wire path hashes them: a
// Claude input is JSON text, a Codex argument a JSON string.
func (b *Backfill) call(id, name, server, args []byte, quoted bool) {
	if len(b.calls) >= maxTools {
		return
	}
	var tc *ToolCall
	b.calls, tc = grow(b.calls)
	*tc = ToolCall{ID: tc.ID[:0], Name: tc.Name[:0], Server: tc.Server[:0], Skill: tc.Skill[:0], input: tc.input[:0]}
	tc.set(id, name, server)
	tc.args = argHash{}
	if quoted {
		tc.args.quoted(args)
		tc.ArgBytes = strLen(args)
	} else {
		tc.args.raw(args)
		tc.ArgBytes = int64(len(args))
		tc.skill(args)
	}
	b.pending = true
}

// result emits the result of the call id: the size of what it returned, and failed when
// the agent says so. It carries the name of the call it answers.
func (b *Backfill) result(id []byte, size int64, failed bool) {
	p := b.packet(KindToolResult, DirOut, b.ts)
	SetField(&p.Model, b.model)
	SetField(&p.CallID, id)
	p.Bytes = size
	if failed {
		SetField(&p.Error, ToolFailed)
	}
	for i := range b.prev {
		if tc := &b.prev[i]; bytes.Equal(tc.ID, p.CallID) {
			SetField(&p.Name, tc.Name)
			SetField(&p.Server, tc.Server)
			break
		}
	}
	b.send(p)
}

// claudeLine reads a Claude Code transcript line: an "assistant" record holds one content
// block of a reply (a reply is several records with one message id), a "user" record the
// results of the calls. Only these members are read: type, timestamp, and in message: id,
// model, usage, content, and in a block: type, id, name, input, tool_use_id, is_error and
// content's size.
func (b *Backfill) claudeLine(m members) {
	var typ, ts, msg, synthetic []byte
	for k, v, ok := m.next(); ok; k, v, ok = m.next() {
		switch string(k) {
		case "type":
			typ = str(v)
		case "timestamp":
			ts = str(v)
		case "message":
			msg = v
		case "isApiErrorMessage":
			synthetic = v
		}
	}
	if m.bad {
		b.stats.Skipped++
		return
	}
	b.setTime(ts)
	switch string(typ) {
	case "assistant":
		if string(synthetic) != "true" {
			b.claudeReply(msg)
		}
	case "user":
		b.Flush()
		b.claudeResults(member(msg, "content"))
	}
}

func (b *Backfill) claudeReply(msg []byte) {
	var id, model, usage, content []byte
	mm, _ := object(msg)
	for k, v, ok := mm.next(); ok; k, v, ok = mm.next() {
		switch string(k) {
		case "id":
			id = str(v)
		case "model":
			model = str(v)
		case "usage":
			usage = v
		case "content":
			content = v
		}
	}
	if string(model) == "<synthetic>" {
		return
	}
	if len(id) == 0 || !bytes.Equal(id, b.cur) { // the next reply
		b.Flush()
		b.cur = append(b.cur[:0], id...)
		b.turn++
		b.tu = Turn{}
		b.resp, b.started = true, b.ts
		b.model = b.model[:0]
	} else if !b.pending && !b.resp { // more of a reply already flushed: its calls only
		b.started = b.ts
	}
	b.pending = true
	if len(model) > 0 {
		b.model = append(b.model[:0], model...)
	}
	b.tu.usage(usage) // the last record's counts are the reply's
	els, _ := array(content)
	for v, ok := els.next(); ok; v, ok = els.next() {
		var typ, bid, name, input []byte
		bm, _ := object(v)
		for k, f, ok := bm.next(); ok; k, f, ok = bm.next() {
			switch string(k) {
			case "type":
				typ = str(f)
			case "id":
				bid = f
			case "name":
				name = f
			case "input":
				input = f
			}
		}
		switch string(typ) {
		case "tool_use", "server_tool_use", "mcp_tool_use":
			b.call(bid, name, nil, input, false)
		}
	}
}

func (b *Backfill) claudeResults(content []byte) {
	els, ok := array(content)
	if !ok {
		return // a prompt: nothing is kept of it
	}
	for v, ok := els.next(); ok; v, ok = els.next() {
		var typ, id, body, failed []byte
		bm, _ := object(v)
		for k, f, ok := bm.next(); ok; k, f, ok = bm.next() {
			switch string(k) {
			case "type":
				typ = str(f)
			case "tool_use_id":
				id = str(f)
			case "content":
				body = f
			case "is_error":
				failed = f
			}
		}
		if string(typ) == "tool_result" && len(id) > 0 {
			b.result(id, int64(len(body)), string(failed) == "true")
		}
	}
}

// codexLine reads a Codex rollout line, {"timestamp", "type", "payload"}: turn_context
// (the model), response_item (function_call, custom_tool_call and local_shell_call, and
// their outputs), and event_msg (token_count, and the ends of MCP, exec and patch calls,
// which say whether a call failed). Codex has no Skill tool: a skill it loads is read as a
// file, and only its OpenTelemetry log reports it, so a rollout makes no skill load.
func (b *Backfill) codexLine(m members) {
	var typ, ts, payload []byte
	for k, v, ok := m.next(); ok; k, v, ok = m.next() {
		switch string(k) {
		case "type":
			typ = str(v)
		case "timestamp":
			ts = str(v)
		case "payload":
			payload = v
		}
	}
	if m.bad {
		b.stats.Skipped++
		return
	}
	b.setTime(ts)
	switch string(typ) {
	case "session_meta":
		if len(b.session) == 0 {
			b.session = append(b.session, str(member(payload, "id"))...)
		}
	case "turn_context":
		b.model = appendString(b.model[:0], member(payload, "model"), maxValue)
	case "response_item":
		b.codexItem(payload)
	case "event_msg":
		b.codexEvent(payload)
	}
}

func (b *Backfill) codexItem(payload []byte) {
	var typ, name, ns, args, input, id, output []byte
	pm, _ := object(payload)
	for k, v, ok := pm.next(); ok; k, v, ok = pm.next() {
		switch string(k) {
		case "type":
			typ = str(v)
		case "name":
			name = v
		case "namespace":
			ns = str(v)
		case "arguments":
			args = v
		case "input":
			input = v
		case "call_id":
			id = v
		case "output":
			output = v
		}
	}
	switch string(typ) {
	case "function_call", "custom_tool_call", "local_shell_call":
		if len(b.calls) == 0 {
			b.started = b.ts
		}
		if string(typ) == "local_shell_call" {
			name, args = localShell, nil
		} else if string(typ) == "custom_tool_call" {
			args = input
		}
		var server []byte
		if s := bytes.TrimSuffix(bytes.TrimPrefix(ns, mcpPrefix), mcpSep); bytes.HasPrefix(ns, mcpPrefix) && len(s) > 0 {
			server = quoteSimple(b.server[:0], s)
		}
		b.call(id, name, server, args, true)
	case "function_call_output", "custom_tool_call_output":
		b.result(str(id), int64(len(output)), false)
	}
}

func (b *Backfill) codexEvent(payload []byte) {
	var typ, id, info, exit, success, result []byte
	pm, _ := object(payload)
	for k, v, ok := pm.next(); ok; k, v, ok = pm.next() {
		switch string(k) {
		case "type":
			typ = str(v)
		case "call_id":
			id = str(v)
		case "info":
			info = v
		case "exit_code":
			exit = v
		case "success":
			success = v
		case "result":
			result = v
		}
	}
	failed := false
	switch string(typ) {
	case "token_count":
		b.codexTokens(info)
		return
	case "mcp_tool_call_end": // {"Ok": {..., "is_error"}} or {"Err": message}
		rm, _ := object(result)
		k, v, _ := rm.next()
		failed = string(k) == "Err" || string(member(v, "is_error")) == "true"
	case "exec_command_end":
		n, ok := number(exit)
		failed = ok && n != 0
	case "patch_apply_end":
		failed = string(success) == "false"
	}
	if failed && len(id) > 0 { // a report of the call's failure, merged with its result by call id
		b.result(id, 0, true)
	}
}

// codexTokens ends a reply at its token_count: Codex counts the cached tokens within the
// input, as the wire path reads them. A token_count that repeats the last total is not a
// new reply.
func (b *Backfill) codexTokens(info []byte) {
	var last, total []byte
	im, _ := object(info)
	for k, v, ok := im.next(); ok; k, v, ok = im.next() {
		switch string(k) {
		case "last_token_usage":
			last = v
		case "total_token_usage":
			total = member(v, "total_tokens")
		}
	}
	if len(last) == 0 {
		return
	}
	n, _ := number(total)
	if n > 0 && uint64(n) == b.last {
		return
	}
	b.last = uint64(max(n, 0))
	b.tu = Turn{}
	um, _ := object(last)
	for k, v, ok := um.next(); ok; k, v, ok = um.next() {
		n, _ := number(v)
		switch string(k) {
		case "input_tokens":
			b.tu.InputTokens = n
		case "cached_input_tokens":
			b.tu.CacheReadTokens = n
		case "cache_write_input_tokens":
			b.tu.CacheWriteTokens = n
		case "output_tokens":
			b.tu.OutputTokens = n
		}
	}
	b.turn++
	b.pending, b.resp = true, true
	if b.started.IsZero() {
		b.started = b.ts
	}
	b.Flush()
	b.started = time.Time{}
}

// quoteSimple writes s as a JSON string into dst, for a server name that has no quote,
// backslash or control character; any other gives an empty string.
func quoteSimple(dst, s []byte) []byte {
	for _, c := range s {
		if c < ' ' || c == '"' || c == '\\' {
			return dst
		}
	}
	return append(append(append(dst, '"'), s...), '"')
}

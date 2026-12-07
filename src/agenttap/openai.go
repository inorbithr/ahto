package agenttap

import "bytes"

// responsesEvent reads one event of a Responses API stream.
func (d *Decoder) responsesEvent(data []byte) bool {
	var typ, resp, item, outIndex, delta []byte
	m, ok := object(data)
	if !ok {
		return false
	}
	for {
		k, v, ok := m.next()
		if !ok {
			break
		}
		switch string(k) {
		case "type":
			typ = v
		case "response":
			resp = v
		case "item":
			item = v
		case "output_index":
			outIndex = v
		case "delta":
			delta = v
		}
	}
	if m.bad {
		return false
	}
	t := &d.Turn
	i, _ := number(outIndex)
	switch string(str(typ)) {
	case "response.created", "response.in_progress", "response.queued":
		return t.response(resp, false, false)
	case "response.completed", "response.incomplete", "response.failed":
		t.Done = true
		return t.response(resp, true, false)
	case "response.output_item.added", "response.output_item.done":
		t.responsesItem(int(i), item, false)
	case "response.function_call_arguments.delta", "response.custom_tool_call_input.delta",
		"response.mcp_call_arguments.delta":
		if tc := t.find(int(i)); tc != nil {
			tc.ArgBytes += strLen(delta)
			tc.args.quoted(delta)
		}
	case "response.output_text.delta", "response.refusal.delta":
		t.text(strLen(delta))
	case "response.reasoning_text.delta", "response.reasoning_summary_text.delta":
		t.thinking(strLen(delta))
	case "error":
		t.setError(data)
	}
	return true
}

// response reads a Response object. final reads why it ended (a stream's last event or a
// reply not streamed); full reads its output items too (only a reply not streamed, since
// a stream already sent them one by one).
func (t *Turn) response(v []byte, final, full bool) bool {
	var status, incomplete []byte
	m, ok := object(v)
	if !ok {
		return false
	}
	for {
		k, val, ok := m.next()
		if !ok {
			break
		}
		switch string(k) {
		case "model":
			set(&t.Model, val)
		case "usage":
			t.usage(val)
		case "error":
			t.setError(val)
		case "status":
			status = val
		case "incomplete_details":
			incomplete = val
		case "output":
			if !full {
				continue
			}
			e, _ := array(val)
			for i := 0; ; i++ {
				item, ok := e.next()
				if !ok {
					break
				}
				t.responsesItem(i, item, true)
			}
		}
	}
	if final {
		if r := member(incomplete, "reason"); len(str(r)) > 0 {
			set(&t.StopReason, r)
		} else {
			set(&t.StopReason, status)
		}
	}
	return !m.bad
}

var callSuffix = []byte("_call")

// responsesItem reads an output item at index i. Every item whose type ends in _call is a
// tool call: function, custom tool, MCP, shell, web search and the rest. full reads the
// output a message or reasoning item holds (a reply not streamed).
func (t *Turn) responsesItem(i int, item []byte, full bool) {
	var typ, id, callID, name, server, args, input, content, summary []byte
	m, _ := object(item)
	for {
		k, v, ok := m.next()
		if !ok {
			break
		}
		switch string(k) {
		case "type":
			typ = v
		case "id":
			id = v
		case "call_id":
			callID = v
		case "name":
			name = v
		case "server_label":
			server = v
		case "arguments":
			args = v
		case "input":
			input = v
		case "content":
			content = v
		case "summary":
			summary = v
		}
	}
	kind := str(typ)
	switch {
	case bytes.HasSuffix(kind, callSuffix):
		tc := t.tool(i)
		if tc == nil {
			return
		}
		if len(str(name)) == 0 {
			name = typ
		}
		if len(str(callID)) == 0 {
			callID = id
		}
		tc.set(callID, name, server)
		if tc.ArgBytes == 0 {
			if a := strLen(args); a > 0 {
				tc.ArgBytes = a
			} else {
				tc.ArgBytes, args = strLen(input), input
			}
			tc.args = argHash{}
			tc.args.quoted(args)
		}
		t.Content = true
	case !full:
	case string(kind) == "message":
		t.parts(content, true)
	case string(kind) == "reasoning":
		t.parts(summary, false)
		t.parts(content, false)
	}
}

// parts counts the text of a message's or a reasoning item's content parts.
func (t *Turn) parts(v []byte, message bool) {
	e, _ := array(v)
	for {
		p, ok := e.next()
		if !ok {
			return
		}
		var typ, text, refusal []byte
		m, _ := object(p)
		for {
			k, v, ok := m.next()
			if !ok {
				break
			}
			switch string(k) {
			case "type":
				typ = v
			case "text":
				text = v
			case "refusal":
				refusal = v
			}
		}
		switch {
		case !message:
			t.thinking(strLen(text))
		case string(str(typ)) == "refusal":
			t.text(strLen(refusal))
		default:
			t.text(strLen(text))
		}
	}
}

// chatEvent reads one event of a Chat Completions stream. Some servers pad the closing
// [DONE] with spaces, so it is matched trimmed.
func (d *Decoder) chatEvent(data []byte) bool {
	if string(bytes.TrimSpace(data)) == "[DONE]" {
		d.Done = true
		return true
	}
	return d.chatChunk(data)
}

// chatChunk reads a chat.completion.chunk, or a whole chat.completion.
func (t *Turn) chatChunk(v []byte) bool {
	m, ok := object(v)
	if !ok {
		return false
	}
	for {
		k, val, ok := m.next()
		if !ok {
			break
		}
		switch string(k) {
		case "model":
			if len(t.Model) == 0 {
				set(&t.Model, val)
			}
		case "usage":
			t.usage(val)
		case "error":
			t.setError(val)
		case "choices":
			t.choices(val)
		}
	}
	return !m.bad
}

// choices reads the first choice; an agent asks for one, and more would count twice.
func (t *Turn) choices(v []byte) {
	e, _ := array(v)
	for {
		c, ok := e.next()
		if !ok {
			return
		}
		var index, msg, finish []byte
		m, _ := object(c)
		for {
			k, v, ok := m.next()
			if !ok {
				break
			}
			switch string(k) {
			case "index":
				index = v
			case "delta", "message":
				msg = v
			case "finish_reason":
				finish = v
			}
		}
		if n, _ := number(index); n != 0 {
			continue
		}
		set(&t.StopReason, finish)
		t.chatMessage(msg)
	}
}

// chatMessage reads a message or a stream's delta of one.
func (t *Turn) chatMessage(v []byte) {
	m, _ := object(v)
	for {
		k, val, ok := m.next()
		if !ok {
			return
		}
		switch string(k) {
		case "content", "refusal":
			t.text(strLen(val))
		case "reasoning_content", "reasoning":
			t.thinking(strLen(val))
		case "tool_calls":
			e, _ := array(val)
			for pos := 0; ; pos++ {
				c, ok := e.next()
				if !ok {
					break
				}
				t.chatToolCall(pos, c)
			}
		}
	}
}

// chatToolCall reads one tool call, or a stream's delta of one, at array position pos.
func (t *Turn) chatToolCall(pos int, c []byte) {
	var index, id, fn []byte
	m, _ := object(c)
	for {
		k, v, ok := m.next()
		if !ok {
			break
		}
		switch string(k) {
		case "index":
			index = v
		case "id":
			id = v
		case "function":
			fn = v
		}
	}
	i := pos
	if n, ok := number(index); ok {
		i = int(n)
	}
	tc := t.tool(i)
	if tc == nil {
		return
	}
	var name, args []byte
	f, _ := object(fn)
	for {
		k, v, ok := f.next()
		if !ok {
			break
		}
		switch string(k) {
		case "name":
			name = v
		case "arguments":
			args = v
		}
	}
	tc.set(id, name, nil)
	tc.ArgBytes += strLen(args)
	tc.args.quoted(args)
	t.Content = true
}

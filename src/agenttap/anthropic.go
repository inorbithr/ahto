package agenttap

// anthropicEvent reads one event of a Messages API stream.
func (d *Decoder) anthropicEvent(data []byte) bool {
	var typ, message, index, block, delta, usage, errv []byte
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
		case "message":
			message = v
		case "index":
			index = v
		case "content_block":
			block = v
		case "delta":
			delta = v
		case "usage":
			usage = v
		case "error":
			errv = v
		}
	}
	if m.bad {
		return false
	}
	t := &d.Turn
	i, _ := number(index)
	switch string(str(typ)) {
	case "message_start":
		return t.anthropicMessage(message)
	case "content_block_start":
		t.anthropicBlock(int(i), block, false)
	case "content_block_delta":
		t.anthropicDelta(int(i), delta)
	case "message_delta":
		set(&t.StopReason, member(delta, "stop_reason"))
		t.usage(usage)
	case "message_stop":
		t.Done = true
	case "error":
		t.setError(errv)
	}
	return true
}

// anthropicDelta reads a content_block_delta's delta.
func (t *Turn) anthropicDelta(i int, delta []byte) {
	var typ, text, thinking, partial []byte
	m, _ := object(delta)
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
		case "thinking":
			thinking = v
		case "partial_json":
			partial = v
		}
	}
	switch string(str(typ)) {
	case "text_delta":
		t.text(strLen(text))
	case "thinking_delta":
		t.thinking(strLen(thinking))
	case "input_json_delta":
		if tc := t.find(i); tc != nil {
			tc.ArgBytes += strLen(partial)
			tc.args.quoted(partial)
			tc.skillDelta(partial)
		}
	}
}

// text and thinking count output; any output is content.
func (t *Turn) text(n int64) {
	t.TextBytes += n
	t.Content = t.Content || n > 0
}

func (t *Turn) thinking(n int64) {
	t.ThinkingBytes += n
	t.Content = t.Content || n > 0
}

// anthropicMessage reads a Message: whole when not streamed, the empty shell that
// message_start carries when streamed.
func (t *Turn) anthropicMessage(v []byte) bool {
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
		case "stop_reason":
			set(&t.StopReason, val)
		case "usage":
			t.usage(val)
		case "error":
			t.setError(val)
		case "content":
			e, _ := array(val)
			for i := 0; ; i++ {
				b, ok := e.next()
				if !ok {
					break
				}
				t.anthropicBlock(i, b, true)
			}
		}
	}
	return !m.bad
}

// anthropicBlock reads a content block at index i; full when it carries its whole
// content (a reply not streamed), not the start of one.
func (t *Turn) anthropicBlock(i int, block []byte, full bool) {
	var typ, id, name, server, input, text, thinking []byte
	m, _ := object(block)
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
		case "name":
			name = v
		case "server_name":
			server = v
		case "input":
			input = v
		case "text":
			text = v
		case "thinking":
			thinking = v
		}
	}
	switch string(str(typ)) {
	case "tool_use", "server_tool_use", "mcp_tool_use":
		tc := t.tool(i)
		if tc == nil {
			return
		}
		tc.set(id, name, server)
		t.Content = true
		if full {
			tc.ArgBytes = int64(len(input))
			tc.args = argHash{}
			tc.args.raw(input)
			tc.skill(input)
		}
	case "text":
		t.text(strLen(text))
	case "thinking":
		t.thinking(strLen(thinking))
	}
}

package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// The size of an MCP answer. A tool answer goes into a model's context, so the gateway
// caps it: every tool takes the two arguments below, which no request message has. An
// answer over max_bytes keeps its largest top-level list (or text) only as far as fits,
// and says so in a "_truncated" field with the skip to ask for next.
const (
	// ArgMaxBytes is the argument that sets the cap of one answer, in bytes of JSON.
	ArgMaxBytes = "max_bytes"
	// ArgSkip is the argument that drops the first items (or lines) of the field a
	// truncated answer named, to read the next part.
	ArgSkip = "skip"
	// DefaultMaxBytes is the cap when the call sets none: about 12,000 tokens.
	DefaultMaxBytes = 48 << 10
	// MaxMaxBytes is the largest cap a call may set.
	MaxMaxBytes = 4 << 20
)

// sizeArgs is the JSON Schema of the two arguments, added to every tool's input. They
// are kept short, since every tool repeats them: the server's instructions say the rest.
// A line-paged tool (linePaged) takes no skip: it reads on from next_start_line.
func sizeArgs(paged bool) map[string]any {
	args := map[string]any{ArgMaxBytes: map[string]any{"type": "integer", "description": "Answer cap in bytes."}}
	if !paged {
		args[ArgSkip] = map[string]any{"type": "integer", "description": "A _truncated answer's next_skip."}
	}
	return args
}

// instructions is what the MCP server says of itself when a session starts.
var instructions = fmt.Sprintf(`ahto answers questions about git repositories: their files, history, `+
	`authors, code and security. Every tool takes two more arguments. max_bytes caps the answer's JSON: %d `+
	`bytes when unset, %d to %d. Over it, the answer's largest list keeps the items that fit (a text, the `+
	`lines), and a "_truncated" field says which field was cut, how many items or lines it has, how many came `+
	`back, and next_skip: call again with skip set to it to read the next part. A tool that reads lines of a `+
	`file (start_line and end_line) takes no skip: its answer holds the whole lines that fit, truncated and `+
	`next_start_line, the start_line to read on from. The tool list may be brief `+
	`(one sentence and the argument types per tool): describe_tools gives the full description and schema of `+
	`the tools it names. A tool's name starts with its group (source, function, security, task, debug, `+
	`agent, base, settings, deps): a client that needs only some groups can ask for /mcp?tools=source,function. `+
	`A commit argument takes a commit id (full or short), a branch, a tag or HEAD, and `+
	`empty for the default branch head: it is optional on purpose, so a call reads the head unless it names `+
	`another commit. Resources: ahto://schema is the lake schema, and ahto://{repo}/{commit}/{+path} a file `+
	`(commit HEAD or - for the head). Which tool, when: start with source_list_repositories, since the other `+
	`tools take the repository id it answers. The most changed files (in a window: since, until), the files `+
	`that change with a path, and the commits that added or removed a text are the built-ins hot_files, `+
	`co_changes and introduced_by, through function_call; hot_files counts commits as git log --no-merges `+
	`--since --until does: merge commits left out, a window by commit time in [since, until). A built-in `+
	`answers {"columns":[...],"rows":[[...]]}, like source_run_query. A built-in that ranks takes args.limit, the most `+
	`rows it answers, so set it to the number the question asks for. Any other count, ranking or question across many `+
	`commits or files is source_run_query (DuckDB SQL, read only) after source_get_schema with table set to `+
	`each table it needs. Who last changed most lines of a file is source_get_blame with authors_only. `+
	`One symbol's definition, callers, tests `+
	`and history is function_call with name explain_symbol; function_list names the other built-ins. Reading `+
	`code is source_find_files or source_search, then source_get_file with start_line and end_line. The `+
	`prompts ahto_start, ahto_explain and ahto_review start these tasks.`,
	DefaultMaxBytes, 1024, MaxMaxBytes)

// Truncated is the "_truncated" field of an answer the gateway cut.
type Truncated struct {
	// Field is the top-level field that was cut; Unit is "items" for a list and "lines"
	// for a text.
	Field string `json:"field"`
	Unit  string `json:"unit"`
	// Total is how many items (or lines) the field has; Skipped how many the call's skip
	// left out; Returned how many the answer holds.
	Total    int `json:"total"`
	Skipped  int `json:"skipped"`
	Returned int `json:"returned"`
	// NextSkip is the skip that reads the next part; 0 when the answer holds the end.
	NextSkip int `json:"next_skip"`
	// MaxBytes is the cap that applied.
	MaxBytes int `json:"max_bytes"`
}

// sizeOptions takes max_bytes and skip out of the arguments of a call; a line-paged
// tool refuses skip.
func sizeOptions(args []byte, paged bool) (rest []byte, maxBytes, skip int, err error) {
	maxBytes = DefaultMaxBytes
	if len(bytes.TrimSpace(args)) == 0 {
		return args, maxBytes, 0, nil
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(args, &m) != nil {
		return args, maxBytes, 0, nil //nolint:nilerr // Decode says what is wrong with it
	}
	_, hasMax := m[ArgMaxBytes]
	_, hasSkip := m[ArgSkip]
	if !hasMax && !hasSkip {
		return args, maxBytes, 0, nil
	}
	if hasMax {
		if !intArg(m[ArgMaxBytes], &maxBytes) || maxBytes < 1024 || maxBytes > MaxMaxBytes {
			return nil, 0, 0, fmt.Errorf("%s must be an integer from 1024 to %d", ArgMaxBytes, MaxMaxBytes)
		}
	}
	if hasSkip && paged {
		return nil, 0, 0, fmt.Errorf("this tool takes no %s: read on with start_line set to next_start_line", ArgSkip)
	}
	if hasSkip {
		if !intArg(m[ArgSkip], &skip) || skip < 0 {
			return nil, 0, 0, fmt.Errorf("%s must be an integer of 0 or more", ArgSkip)
		}
	}
	delete(m, ArgMaxBytes)
	delete(m, ArgSkip)
	rest, err = json.Marshal(m)
	return rest, maxBytes, skip, err
}

// intArg reads a whole number given as a JSON number or as a string holding one
// ("400000"), as models often send it and as protojson reads the request's own integers.
func intArg(raw json.RawMessage, n *int) bool {
	if json.Unmarshal(raw, n) == nil {
		return true
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return false
	}
	v, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return false
	}
	*n = v
	return true
}

// member is one top-level field of an answer, in its order.
type member struct {
	key string
	raw json.RawMessage
}

// fit cuts raw, a JSON answer, to maxBytes: the largest top-level list keeps the items
// after skip that fit, or, when the largest field is a string, the lines after skip that
// fit. An answer that fits, and one that is not an object, comes back as it is, with
// skip applied. Only one field is cut, and at least one item (or line) of it comes back,
// so next_skip always moves on; an answer whose other fields pass the cap on their own
// stays over it.
func fit(raw []byte, maxBytes, skip int) []byte {
	if len(raw) <= maxBytes && skip == 0 {
		return raw
	}
	members, ok := objectMembers(raw)
	if !ok {
		return raw
	}
	big, size := -1, 0
	for i, m := range members {
		if c := m.raw[0]; (c == '[' || c == '"') && len(m.raw) > size {
			big, size = i, len(m.raw)
		}
	}
	if big < 0 {
		return raw
	}
	var parts []json.RawMessage
	unit := "items"
	if members[big].raw[0] == '[' {
		if json.Unmarshal(members[big].raw, &parts) != nil {
			return raw
		}
	} else {
		var s string
		if json.Unmarshal(members[big].raw, &s) != nil {
			return raw
		}
		unit = "lines"
		for _, line := range strings.SplitAfter(s, "\n") {
			if line != "" {
				b, _ := json.Marshal(line)
				parts = append(parts, b)
			}
		}
	}
	t := Truncated{Field: members[big].key, Unit: unit, Total: len(parts), Skipped: min(skip, len(parts)), MaxBytes: maxBytes}
	parts = parts[t.Skipped:]

	// What the answer costs without the cut field, and with a _truncated of the widest
	// numbers it can hold.
	note, _ := json.Marshal(Truncated{Field: t.Field, Unit: unit, Total: t.Total, Skipped: t.Total, Returned: t.Total, NextSkip: t.Total, MaxBytes: maxBytes})
	fixed := 2 + len(`"_truncated":`) + len(note) + 1
	for i, m := range members {
		if i != big {
			fixed += len(m.key) + 3 + len(m.raw) + 1
		}
	}
	fixed += len(t.Field) + 3 + 2 // the key and the brackets (or quotes) of the cut field
	n, used := 0, fixed
	for _, p := range parts {
		cost := len(p) + 1
		if unit == "lines" {
			cost = len(p) - 2 // the quotes are counted once
		}
		if used+cost > maxBytes {
			break
		}
		used += cost
		n++
	}
	if n == len(parts) && t.Skipped == 0 {
		return raw // it fits after all
	}
	if n == 0 && len(parts) > 0 {
		n = 1 // the other fields pass the cap alone: one item still moves the reader on
	}
	t.Returned = n
	if t.Skipped+n < t.Total {
		t.NextSkip = t.Skipped + n
	}
	var cut json.RawMessage
	if unit == "items" {
		cut, _ = json.Marshal(parts[:n])
	} else {
		var b strings.Builder
		for _, p := range parts[:n] {
			var line string
			_ = json.Unmarshal(p, &line)
			b.WriteString(line)
		}
		cut, _ = json.Marshal(b.String())
	}
	members[big].raw = cut
	note, _ = json.Marshal(t)
	return writeMembers(append(members, member{"_truncated", note}))
}

// writeMembers writes the fields as one JSON object, in their order.
func writeMembers(members []member) []byte {
	var out bytes.Buffer
	out.WriteByte('{')
	for i, m := range members {
		if i > 0 {
			out.WriteByte(',')
		}
		k, _ := json.Marshal(m.key)
		out.Write(k)
		out.WriteByte(':')
		out.Write(m.raw)
	}
	out.WriteByte('}')
	return out.Bytes()
}

// objectMembers reads the top-level fields of a JSON object in their order.
func objectMembers(raw []byte) ([]member, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, false
	}
	var out []member
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, false
		}
		key, _ := tok.(string)
		var v json.RawMessage
		if dec.Decode(&v) != nil || len(v) == 0 {
			return nil, false
		}
		out = append(out, member{key, v})
	}
	return out, true
}

// prune leaves out of an MCP answer the object fields that hold nothing: null, [] and
// {}, at any depth, and so an object left with no fields. A list keeps every item, since
// a place in a list means something (a column's values, its nulls). A function's rows
// (a Batch, column by column) are written row by row, as source_run_query answers them,
// and lifted to the top (compactBatch, hoistRows). ToJSON writes every
// field so a REST answer keeps one shape; a model reads every byte of an MCP answer, and
// in a short rows answer the empty lists were about a quarter of it. Zeros, false and
// empty strings stay, so a count of 0 still reads as 0.
func prune(raw []byte) []byte {
	out, _ := pruneValue(raw)
	return hoistRows(out)
}

// hoistRows lifts a compacted Batch in an answer's top-level rows field up a level:
// {"rows":{"columns":[...],"rows":[[...]]},...} becomes {"columns":[...],"rows":[[...]],...}.
// Then rows is a top-level list, which fit pages a row at a time with skip.
func hoistRows(raw []byte) []byte {
	members, ok := objectMembers(raw)
	if !ok {
		return raw
	}
	at := -1
	for i, m := range members {
		switch m.key {
		case "columns":
			return raw
		case "rows":
			at = i
		}
	}
	if at < 0 {
		return raw
	}
	inner, ok := objectMembers(members[at].raw)
	if !ok || len(inner) != 2 || inner[0].key != "columns" || inner[1].key != "rows" {
		return raw
	}
	out := append([]member{}, members[:at]...)
	out = append(out, inner...)
	out = append(out, members[at+1:]...)
	return writeMembers(out)
}

// pruneValue is raw pruned, and whether it holds nothing.
func pruneValue(raw []byte) ([]byte, bool) {
	raw = bytes.TrimSpace(raw)
	switch {
	case string(raw) == "null":
		return raw, true
	case len(raw) > 0 && raw[0] == '{':
		members, ok := objectMembers(raw)
		if !ok {
			return raw, false
		}
		if rows, ok := compactBatch(members); ok {
			return rows, false
		}
		var b bytes.Buffer
		b.WriteByte('{')
		n := 0
		for _, m := range members {
			v, empty := pruneValue(m.raw)
			if empty {
				continue
			}
			if n > 0 {
				b.WriteByte(',')
			}
			key, _ := json.Marshal(m.key)
			b.Write(key)
			b.WriteByte(':')
			b.Write(v)
			n++
		}
		b.WriteByte('}')
		return b.Bytes(), n == 0
	case len(raw) > 0 && raw[0] == '[':
		var items []json.RawMessage
		if json.Unmarshal(raw, &items) != nil {
			return raw, false
		}
		var b bytes.Buffer
		b.WriteByte('[')
		for i, item := range items {
			if i > 0 {
				b.WriteByte(',')
			}
			v, _ := pruneValue(item)
			b.Write(v)
		}
		b.WriteByte(']')
		return b.Bytes(), len(items) == 0
	}
	return raw, false
}

// batchColumnKeys are the fields of a Batch column (ahto.function.v1.Column).
var batchColumnKeys = map[string]bool{
	"name": true, "type": true, "strings": true, "ints": true, "floats": true,
	"bools": true, "blobs": true, "nulls": true,
}

// compactBatch writes a Batch, {"rows":N,"columns":[{"name","type","strings"|"ints"|...,
// "nulls"}]}, as {"columns":[names],"rows":[[values]]}: the shape source_run_query
// answers, with a null where the column's nulls says so and an int as a number. Column
// by column, each value's place was its row, so a cut list (fit) lost rows' alignment
// and a model had to zip the lists itself; the names and types were also repeated per
// column. It reports false for anything else, which then prunes as it was.
func compactBatch(members []member) ([]byte, bool) {
	var count int64
	var cols []json.RawMessage
	for _, m := range members {
		switch m.key {
		case "rows":
			s := strings.Trim(string(bytes.TrimSpace(m.raw)), `"`)
			n, err := strconv.ParseInt(s, 10, 64)
			if err != nil || n < 0 {
				return nil, false
			}
			count = n
		case "columns":
			if json.Unmarshal(m.raw, &cols) != nil {
				return nil, false
			}
		default:
			return nil, false
		}
	}
	if cols == nil {
		return nil, false
	}
	names := make([]string, len(cols))
	values := make([][]json.RawMessage, len(cols))
	nulls := make([][]bool, len(cols))
	for i, c := range cols {
		fields, ok := objectMembers(c)
		if !ok {
			return nil, false
		}
		named := false
		for _, f := range fields {
			if !batchColumnKeys[f.key] {
				return nil, false
			}
			switch f.key {
			case "name":
				if json.Unmarshal(f.raw, &names[i]) != nil {
					return nil, false
				}
				named = true
			case "type":
			case "nulls":
				if json.Unmarshal(f.raw, &nulls[i]) != nil {
					return nil, false
				}
			default:
				var vs []json.RawMessage
				if json.Unmarshal(f.raw, &vs) != nil {
					return nil, false
				}
				if len(vs) == 0 {
					continue
				}
				if values[i] != nil {
					return nil, false
				}
				if f.key == "ints" {
					for j, v := range vs {
						vs[j] = unquoteInt(v)
					}
				}
				values[i] = vs
			}
		}
		if !named {
			return nil, false
		}
	}
	var b bytes.Buffer
	head, _ := json.Marshal(names)
	b.WriteString(`{"columns":`)
	b.Write(head)
	b.WriteString(`,"rows":[`)
	for r := int64(0); r < count; r++ {
		if r > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('[')
		for i := range cols {
			if i > 0 {
				b.WriteByte(',')
			}
			switch {
			case r < int64(len(nulls[i])) && nulls[i][r], r >= int64(len(values[i])):
				b.WriteString("null")
			default:
				b.Write(bytes.TrimSpace(values[i][r]))
			}
		}
		b.WriteByte(']')
	}
	b.WriteString("]}")
	return b.Bytes(), true
}

// unquoteInt is an int64 that protojson wrote as a string ("40") written as a number.
func unquoteInt(v json.RawMessage) json.RawMessage {
	var s string
	if json.Unmarshal(v, &s) != nil {
		return v
	}
	if _, err := strconv.ParseInt(s, 10, 64); err != nil {
		return v
	}
	return json.RawMessage(s)
}

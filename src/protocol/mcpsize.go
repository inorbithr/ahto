package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The size of an MCP answer. A tool answer goes into a model's context, so the gateway
// caps it: every tool takes the two arguments below, which no request message has. An
// answer over max_bytes keeps its largest list (or text) only as far as fits,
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
	`agent, base, settings, deps): a client that needs only some groups can ask for /mcp?tools=source,function, and core+task lists the core tools and the task group. `+
	`A commit argument takes a commit id (full or short), a branch, a tag or HEAD, and `+
	`empty for the default branch head: it is optional on purpose, so a call reads the head unless it names `+
	`another commit. Resources: ahto://schema is the lake schema, and ahto://{repo}/{commit}/{+path} a file `+
	`(commit HEAD or - for the head). skill://ahto-mcp/SKILL.md is the skill for these tools (which one when, and what not to `+
	`do); skills/list names the skills. Which tool, when: start with source_list_repositories, since the other `+
	`tools take the repository id it answers. Most questions are one call: explain_symbol, impact, relevant_tests or another built-in through function_call (its args are `+
	`strings; a built-in that ranks takes args.limit, the most rows it answers, so set it to the number the `+
	`question asks for). Where a symbol is defined (line is its func line, after the doc comment), who calls `+
	`it (one caller row per call, tests included; a more row says how many were left out) and its `+
	`tests: explain_symbol with args.name (up to 8 names at once). args.section asks only the parts the question `+
	`needs: code for the definitions' lines, history or owner (left out unless named), `+
	`(section=definition for where it is, section=caller,test to count its calls: the caller `+
	`and test rows plus what a more row adds). The most changed files: hot_files, args.last=N for the last N `+
	`commits, since and until for a window (RFC 3339 times, as 2020-01-01T00:00:00Z). The exported methods of a type: exported_api with args.container `+
	`and args.path. Files and lines under a directory, at any depth: language_breakdown with args.path. The `+
	`files that change with a path: co_changes. The commits that added or removed a text: introduced_by. `+
	`Commits by weekday and hour: commit_heatmap; one line per repository (commits, authors, first and last `+
	`time, head): repo_summary. Who `+
	`made the most commits under a path is source_list_authors with path; the commit that added a file is the `+
	`first of source_list_history with path, oldest_first and page_size 1; a go.mod or any other file is source_get_file. The packages `+
	`a go.mod, package.json or other manifest requires and their versions: `+
	`security_list_dependencies with ecosystem and direct_only. How many a manifest requires: source_get_file `+
	`of it answers manifest with the direct and indirect counts, its every require line (do not count lines). Who last changed `+
	`most lines of a file is source_get_blame with authors_only. For agent runs, call run_summary for one line `+
	`per run and run_changes for what one run changed, rather than SQL over run_events. Any other count, `+
	`ranking or question across many commits or files is source_run_query (DuckDB SQL, read only) after `+
	`one source_get_schema call with table set to every table it needs, comma separated (commits,repo_commits); `+
	`commits_of(repo_id or name, 'head') is the default branch's history, what git log lists, with a `+
	`repo_id column; commits_of(repo, '<commit id, branch or tag>') is git log <rev>; commits_of(NULL, 'head') is every repository's, so a question across repositories groups on repo_id `+
	`or uses INTERSECT in one query. Use it, not repo_commits, which holds every branch; in SQL `+
	`a repository is repo_id IN (SELECT repo_id FROM repositories WHERE display_name LIKE '%%/name'), so a query `+
	`needs no source_list_repositories first. function_list names the other built-ins. Reading `+
	`code is source_find_files or source_search, then source_get_file with start_line and end_line, or match. The `+
	`Row answers are {columns, rows}: a column that is null in every row is not listed, a row shorter than columns ends in nulls, `+
	`a field that is false or an unspecified enum is left out, and a number is never left out (a line 0 is 0). A caller or reference detail names its `+
	`definition ("of Name at path:line") only when the name has several.`+
	`prompts ahto_start, ahto_explain and ahto_review start these tasks.`,
	DefaultMaxBytes, 1024, MaxMaxBytes)

// coreInstructions are the instructions of a core view (/mcp?tools=core): as short as
// they can be. A client writes a server's instructions into each new conversation, while
// the tool list sits in the part of the prompt it caches across conversations, so what a
// core view's tools need to say is in coreDescriptions, beside the tool it is about.
var coreInstructions = `ahto answers questions about git repositories. A cut answer has "_truncated" ` +
	`with next_skip (or next_start_line for file lines): call again with skip (or start_line) set to it. ` +
	`A commit argument is optional and defaults to the head. describe_tools names the other tools.`

// coreDescriptions replace the descriptions of a core view's tools: short, with which tool
// answers what and the tables a query reads, so a question needs no source_get_schema or
// describe_tools call first. A listed tool with no entry keeps its own description.
var coreDescriptions = map[string]string{
	"source_list_repositories": `Lists repositories. Call it first: other tools take its repository ids.`,
	"source_run_query": `Read-only DuckDB SELECT or WITH, no recursion or schema names: counts, rankings, ` +
		`anything across many commits or files. Tables: commits(commit_oid, parent_count, ` +
		`author_name, author_email, author_ts, committer_ts, message); repositories(repo_id, display_name ` +
		`host/path); changes(commit_oid, status A/D/M/T, path, old_oid, new_oid) against the first parent; ` +
		`path_changes: changes plus author_name, author_email, author_ts, subject, line_count, language, ` +
		`is_test; commit_parents(commit_oid, idx, parent_oid); commits_of(repo id or name, 'head' or a ` +
		`commit id, branch or tag) is git log <rev>: the commits columns plus repo_id; commits_of(NULL, 'head') is every repository's, so group on repo_id ` +
		`or INTERSECT. Paths start at the repository root. Times are Unix seconds: --since and ` +
		`--until compare committer_ts, --no-merges is parent_count < 2. Most changed files: hot_files. ` +
		`author_email is a hash: group on it, show author_name.`,
	"function_call": `Calls a built-in; args.limit caps ranked rows. ` +
		`explain_symbol, explain_change, impact, relevant_tests and hot_files are tools of their own. exported_api with args.container and args.path: a type's methods and fields. ` +
		`language_breakdown with args.path: files and lines under a directory. co_changes: files changed ` +
		`with a path. introduced_by: commits adding or removing a text.`,
	"source_list_authors": `Authors of non-merge commits that change a path, most first: who owns it.`,
	"source_get_blame":    `The last commit per line of a file. authors_only: who last changed most lines.`,
	"source_get_file": `One file at a commit, with top authors. content=true adds its text; ` +
		`start_line and end_line read part; match (a regex): only matching lines, as grep -n.`,
	"source_list_history": `Commits that change a path, newest first, first-parent. ` +
		`Page with page_token.`,
	"source_search":           `Finds files, symbols, commits, people, code with all words of text (a|b: or), in path.`,
	"source_get_file_summary": `Totals under a path at any depth: files, bytes, lines, folders, per language, the most-changed files.`,
	"source_get_commit":       `One commit: author, message, parents and the files it changes.`,
	"source_find_files":       `Files whose path contains text, ignoring case; all for empty text.`,
}

// coreTool is the tool a core view lists: t with its core description, if it has one.
func coreTool(t *mcp.Tool) *mcp.Tool {
	desc, ok := coreDescriptions[t.Name]
	if !ok {
		return t
	}
	c := *t
	c.Description = desc
	c.Title = "" // for a person's menu: a model reads the name
	return &c
}

// Truncated is the "_truncated" field of an answer the gateway cut.
type Truncated struct {
	// Field is the field that was cut, "outer.inner" when it sits in a top-level object;
	// Unit is "items" for a list and "lines" for a text.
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
	// Also lists the other lists that were cut to leave room, from their ends, or left out
	// of a page after the first; Hint says how to read the rest of them.
	Also []Cut  `json:"also,omitempty"`
	Hint string `json:"hint,omitempty"`
}

// Cut is a list that was cut beside the one the _truncated field is about. Total is the
// items it has and Returned the ones this answer holds: none on a page after the first,
// which leaves it out and still names it.
type Cut struct {
	Field    string `json:"field"`
	Total    int    `json:"total"`
	Returned int    `json:"returned"`
}

// sizeOptions takes max_bytes and skip out of the arguments of a call; a line-paged
// tool refuses skip.
func sizeOptions(a *argSet, paged bool) (rest []byte, maxBytes, skip int, err error) {
	maxBytes = DefaultMaxBytes
	m, ok := a.object()
	if !ok || a.empty {
		return a.raw, maxBytes, 0, nil // empty, or Decode says what is wrong with it
	}
	_, hasMax := m[ArgMaxBytes]
	_, hasSkip := m[ArgSkip]
	if !hasMax && !hasSkip {
		rest, err = a.bytes()
		return rest, maxBytes, 0, err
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
	left := make(map[string]json.RawMessage, len(m))
	for k, v := range m {
		if k != ArgMaxBytes && k != ArgSkip {
			left[k] = v
		}
	}
	rest, err = json.Marshal(left)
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

// fit cuts raw, a JSON answer, to maxBytes: the largest list after skip that fits, or,
// when the largest field is a string, the lines after skip that fit. The field is a
// top-level one, or one inside a top-level object ("export.ops" when the answer is
// {"export":{"ops":[...]}}): a tool whose answer wraps its list in one message is cut
// like the others. An answer that fits, and one that is not an object, comes back as it
// is, with skip applied. Only one field is cut, and at least one item (or line) of it
// comes back, so next_skip always moves on: a single item larger than the cap is still
// returned whole, and the answer is then over the cap.
//
// The other lists, at the top and in the objects at the top, are kept whole, unless
// together they would take more than half the cap: they are then cut from the end to
// leave room, largest first. A list cut so is sent on the first page only (on a page
// after it, skip above 0, it is left out, so no page repeats the same prefix). "also" in
// _truncated says which were cut, and its hint says how to read the rest: those lists
// have no skip, so the call has to ask for less (narrower filters).
func fit(raw []byte, maxBytes, skip int) []byte {
	if len(raw) <= maxBytes && skip == 0 {
		return raw
	}
	members, ok := objectMembers(raw)
	if !ok {
		return raw
	}
	// subs holds the fields of every top-level object, so a list one object down is
	// reached and written back through its object.
	subs := map[int][]member{}
	// The largest list or string, at the top or one object down.
	big, inner, size := -1, -1, 0
	for i, m := range members {
		switch c := m.raw[0]; c {
		case '[', '"':
			if len(m.raw) > size {
				big, inner, size = i, -1, len(m.raw)
			}
		case '{':
			sub, ok := objectMembers(m.raw)
			if !ok {
				continue
			}
			subs[i] = sub
			for j, sm := range sub {
				if c := sm.raw[0]; (c == '[' || c == '"') && len(sm.raw) > size {
					big, inner, size = i, j, len(sm.raw)
				}
			}
		}
	}
	if big < 0 {
		return raw
	}
	target := &members[big]
	field := target.key
	if inner >= 0 {
		target = &subs[big][inner]
		field += "." + target.key
	}
	var parts []json.RawMessage
	unit := "items"
	if target.raw[0] == '[' {
		if json.Unmarshal(target.raw, &parts) != nil {
			return raw
		}
	} else {
		var s string
		if json.Unmarshal(target.raw, &s) != nil {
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
	t := Truncated{Field: field, Unit: unit, Total: len(parts), Skipped: min(skip, len(parts)), MaxBytes: maxBytes}
	parts = parts[t.Skipped:]

	// set puts v in the cut field; the answer is then written from members.
	set := func(v json.RawMessage) {
		target.raw = v
		if inner >= 0 {
			members[big].raw = writeMembers(subs[big])
		}
	}
	empty := json.RawMessage("[]")
	if unit == "lines" {
		empty = json.RawMessage(`""`)
	}
	set(empty)
	t.Also = trimOthers(members, subs, target, skip > 0, maxBytes/2)
	if len(t.Also) > 0 {
		t.Hint = alsoHint
	}

	// What the answer costs with the cut field empty, and with a _truncated of the widest
	// numbers it can hold.
	wide := t
	wide.Skipped, wide.Returned, wide.NextSkip = t.Total, t.Total, t.Total
	note, _ := json.Marshal(wide)
	used := len(writeMembers(append(slices.Clone(members), member{"_truncated", note})))
	n := 0
	for _, p := range parts {
		cost := len(p) // an item after the first has a comma before it
		if unit == "lines" {
			cost -= 2 // the quotes are counted once
		} else if n > 0 {
			cost++
		}
		if used+cost > maxBytes {
			break
		}
		used += cost
		n++
	}
	if n == len(parts) && t.Skipped == 0 && len(t.Also) == 0 {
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
	set(cut)
	note, _ = json.Marshal(t)
	return writeMembers(append(members, member{"_truncated", note}))
}

// alsoHint is what _truncated says when "also" is set.
const alsoHint = "The lists in also are cut and have no skip: they come with the first page only, and the rest " +
	"of them cannot be paged. Narrower filters give a different, smaller set, not the remainder."

// trimOthers cuts the lists of the answer other than target (the field fit cuts): those
// at the top, and those in a top-level object. They are cut from their ends, the largest
// first, until the answer with target empty is within budget or they are all empty. A
// list that stays whole is kept on every page. The columns of a rows answer are never cut:
// rows cannot be read without them. One that was cut is, with drop set (a page after the first), left out, so no
// page repeats the same cut prefix. It says which it cut: the target is empty on every
// page, so every page decides the same.
func trimOthers(members []member, subs map[int][]member, target *member, drop bool, budget int) []Cut {
	over := len(writeMembers(members)) - budget
	if over <= 0 {
		return nil
	}
	type slot struct {
		name   string
		m      *member
		parent int // index of the object that holds it, -1 at the top
	}
	var order []slot
	for i := range members {
		m := &members[i]
		// "columns" is the column list of a rows answer (from mcpJSON in mcprows.go), top level
		// only: a "columns" list inside an object is not exempt.
		if m != target && m.key != "columns" && m.raw[0] == '[' && len(m.raw) > 2 {
			order = append(order, slot{m.key, m, -1})
		}
		for j := range subs[i] {
			sm := &subs[i][j]
			if sm != target && sm.raw[0] == '[' && len(sm.raw) > 2 {
				order = append(order, slot{m.key + "." + sm.key, sm, i})
			}
		}
	}
	slices.SortStableFunc(order, func(a, b slot) int { return len(b.m.raw) - len(a.m.raw) })
	var out []Cut
	for _, s := range order {
		if over <= 0 {
			break
		}
		var items []json.RawMessage
		if json.Unmarshal(s.m.raw, &items) != nil {
			continue
		}
		keep := len(items)
		for keep > 0 && over > 0 {
			keep--
			over -= len(items[keep]) + 1
		}
		cut := keep
		if drop {
			cut = 0 // the first page had its first items; this one leaves the list out
		}
		s.m.raw, _ = json.Marshal(items[:cut])
		if s.parent >= 0 {
			members[s.parent].raw = writeMembers(subs[s.parent])
		}
		out = append(out, Cut{Field: s.name, Total: len(items), Returned: cut})
	}
	return out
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

// prune leaves out of an MCP answer the object fields that hold nothing: null, "", [] and
// {}, at any depth, and so an object left with no fields; and the ones that hold the proto
// default of a flag or an enum: false and an enum's *_UNSPECIFIED (a field that is not
// there is false, or unspecified). A list keeps every item, since a place in a list means
// something (a column's values, its nulls, a false in a list of flags). ToJSON writes every
// field so a REST answer keeps one shape; a model reads every byte of an MCP answer, and
// in a short rows answer the empty lists were about a quarter of it. Zeros stay, so a
// count or a line of 0 still reads as 0, and so does a list item that is an empty string.
func prune(raw []byte) []byte {
	out, _ := pruneValue(raw)
	return out
}

// unspecified is an enum's zero value as protojson writes it: NAME_SOURCE_UNSPECIFIED.
var unspecified = regexp.MustCompile(`^"[A-Z][A-Z0-9_]*_UNSPECIFIED"$`)

// isDefaultFlag reports whether v, an object field's value, is false or an unspecified
// enum: the proto default, which the answer's reader takes for a field that is not there.
// NAME_SOURCE_COMMIT, the name the commits carry, is left out the same way: an Owner with
// no name_source has the name as committed (REST and gRPC answers state it).
func isDefaultFlag(v []byte) bool {
	return string(v) == "false" || unspecified.Match(v) || string(v) == `"NAME_SOURCE_COMMIT"`
}

// pruneValue is raw pruned, and whether it holds nothing.
func pruneValue(raw []byte) ([]byte, bool) {
	raw = bytes.TrimSpace(raw)
	switch {
	case string(raw) == "null", string(raw) == `""`:
		return raw, true
	case len(raw) > 0 && raw[0] == '{':
		members, ok := objectMembers(raw)
		if !ok {
			return raw, false
		}
		var b bytes.Buffer
		b.WriteByte('{')
		n := 0
		for _, m := range members {
			v, empty := pruneValue(m.raw)
			if empty || isDefaultFlag(v) {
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

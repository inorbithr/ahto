package protocol

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/lake"
)

func TestFit(t *testing.T) {
	items := make([]string, 200)
	for i := range items {
		items[i] = fmt.Sprintf("item-%03d-%s", i, strings.Repeat("x", 40))
	}
	raw, _ := json.Marshal(map[string]any{"repo": "r", "files": items, "count": 200})

	// Under the cap and with no skip, the answer is the same bytes.
	if got := fit(raw, len(raw), 0); string(got) != string(raw) {
		t.Fatalf("fits: %s", got)
	}

	// Read it all in parts: every part fits, keeps the other fields, and the parts put
	// together are the whole list.
	var all []string
	skip, parts := 0, 0
	for {
		out := fit(raw, 2048, skip)
		if len(out) > 2048 {
			t.Fatalf("part of %d bytes over the cap", len(out))
		}
		var got struct {
			Repo  string     `json:"repo"`
			Files []string   `json:"files"`
			Count int        `json:"count"`
			Cut   *Truncated `json:"_truncated"`
		}
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatal(err)
		}
		if got.Repo != "r" || got.Count != 200 || got.Cut == nil || got.Cut.Field != "files" || got.Cut.Unit != "items" ||
			got.Cut.Total != 200 || got.Cut.Skipped != skip || got.Cut.Returned != len(got.Files) || got.Cut.MaxBytes != 2048 {
			t.Fatalf("part %d: %+v %+v", parts, got, got.Cut)
		}
		all = append(all, got.Files...)
		parts++
		if got.Cut.NextSkip == 0 {
			break
		}
		skip = got.Cut.NextSkip
	}
	if strings.Join(all, ",") != strings.Join(items, ",") || parts < 4 {
		t.Errorf("%d parts, %d items", parts, len(all))
	}

	// A text is cut at whole lines.
	var b strings.Builder
	for i := range 300 {
		fmt.Fprintf(&b, "line %d \"quoted\" \\ tab\t\n", i)
	}
	raw, _ = json.Marshal(map[string]any{"path": "a.go", "content": b.String()})
	var text string
	for skip := 0; ; {
		out := fit(raw, 1500, skip)
		var got struct {
			Content string     `json:"content"`
			Cut     *Truncated `json:"_truncated"`
		}
		if len(out) > 1500 || json.Unmarshal(out, &got) != nil || got.Cut == nil || got.Cut.Unit != "lines" || got.Cut.Total != 300 {
			t.Fatalf("text part: %d bytes %s", len(out), out[:min(len(out), 200)])
		}
		if !strings.HasSuffix(got.Content, "\n") {
			t.Fatalf("not cut at a line: %q", got.Content[len(got.Content)-10:])
		}
		text += got.Content
		if got.Cut.NextSkip == 0 {
			break
		}
		skip = got.Cut.NextSkip
	}
	if text != b.String() {
		t.Error("the text parts do not add up to the text")
	}

	// Fields that pass the cap alone still let the reader move on: one item per part.
	raw, _ = json.Marshal(map[string]any{"meta": strings.Repeat("m", 3000), "items": []string{"a", "b", "c"}, "more": []string{strings.Repeat("z", 4000)}})
	for skip, n := 0, 0; ; n++ {
		var got struct {
			Items []string   `json:"items"`
			Cut   *Truncated `json:"_truncated"`
		}
		if json.Unmarshal(fit(raw, 1024, skip), &got) != nil || got.Cut == nil || n > 3 {
			t.Fatalf("over the cap alone, part %d: %+v", n, got)
		}
		if got.Cut.NextSkip == 0 {
			break
		}
		if got.Cut.NextSkip <= skip {
			t.Fatalf("next_skip %d does not move on from %d", got.Cut.NextSkip, skip)
		}
		skip = got.Cut.NextSkip
	}

	// Not an object, or nothing to cut: as it is.
	for _, in := range []string{`[1,2,3]`, `{"a":1,"b":2}`} {
		if got := fit([]byte(in), 1024, 0); string(got) != in {
			t.Errorf("%s: %s", in, got)
		}
	}
}

func TestSizeOptions(t *testing.T) {
	rest, maxBytes, skip, err := sizeOptions(newArgSet([]byte(`{"path":"a","max_bytes":4096,"skip":10}`)), false)
	if err != nil || string(rest) != `{"path":"a"}` || maxBytes != 4096 || skip != 10 {
		t.Errorf("%s %d %d %v", rest, maxBytes, skip, err)
	}
	rest, maxBytes, skip, err = sizeOptions(newArgSet([]byte(`{"path":"a"}`)), false)
	if err != nil || string(rest) != `{"path":"a"}` || maxBytes != DefaultMaxBytes || skip != 0 {
		t.Errorf("unset: %s %d %d %v", rest, maxBytes, skip, err)
	}
	// Models often send a number as a string; it is read like the number.
	rest, maxBytes, skip, err = sizeOptions(newArgSet([]byte(`{"path":"a","max_bytes":"400000","skip":" 20"}`)), false)
	if err != nil || string(rest) != `{"path":"a"}` || maxBytes != 400000 || skip != 20 {
		t.Errorf("strings: %s %d %d %v", rest, maxBytes, skip, err)
	}
	for _, bad := range []string{`{"max_bytes":10}`, `{"max_bytes":"big"}`, `{"max_bytes":"10"}`, `{"max_bytes":"4096.5"}`,
		`{"skip":-1}`, `{"skip":"-1"}`, `{"max_bytes":99999999}`, `{"max_bytes":true}`} {
		if _, _, _, err := sizeOptions(newArgSet([]byte(bad)), false); err == nil {
			t.Errorf("%s was taken", bad)
		}
	}
	// A line-paged tool reads on with start_line, never skip.
	if _, _, _, err := sizeOptions(newArgSet([]byte(`{"skip":10}`)), true); err == nil {
		t.Error("a line-paged tool took skip")
	}
	if _, maxBytes, _, err := sizeOptions(newArgSet([]byte(`{"max_bytes":2048}`)), true); err != nil || maxBytes != 2048 {
		t.Errorf("a line-paged tool's max_bytes: %d %v", maxBytes, err)
	}
}

// TestPrune leaves out fields that hold nothing (null, "", [] and {}), at any depth, and
// false and an unspecified enum in an object, and keeps list places, zeros and the text of what stays.
func TestPrune(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{`{"a":[],"b":null,"c":{},"d":0,"e":true,"f":""}`, `{"d":0,"e":true}`},
		// A false flag and an unspecified enum are the proto default: left out of an object, kept in a list.
		{`{"binary":false,"vendored":true,"name_source":"NAME_SOURCE_UNSPECIFIED","kind":"NAME_SOURCE_GIT","o":{"x":false}}`, `{"vendored":true,"kind":"NAME_SOURCE_GIT"}`},
		// The name the commits carry is the default of an owner's name_source: left out too.
		{`{"name":"Bo","name_source":"NAME_SOURCE_COMMIT","other":"NAME_SOURCE_MAILMAP"}`, `{"name":"Bo","other":"NAME_SOURCE_MAILMAP"}`},
		{`{"flags":[false,true],"text":"NAME_SOURCE_UNSPECIFIED here","s":"UNSPECIFIED"}`, `{"flags":[false,true],"text":"NAME_SOURCE_UNSPECIFIED here","s":"UNSPECIFIED"}`},
		// A zero is a value: a line 0, a count 0 and a size "0" stay.
		{`{"line":0,"commits":"0","size":0,"truncated":false}`, `{"line":0,"commits":"0","size":0}`},
		{`{"rows":{"rows":"2","columns":[{"name":"p","strings":["x",""],"ints":[],"nulls":[]},{"name":"n","ints":["0","4"],"nulls":[true,false]}]},"logs":[],"error":null}`,
			`{"rows":{"rows":"2","columns":[{"name":"p","strings":["x",""]},{"name":"n","ints":["0","4"],"nulls":[true,false]}]}}`},
		{`{"a":{"b":{"c":[]}},"k":1}`, `{"k":1}`},
		{`{"list":[null,{},{"x":[]},[]]}`, `{"list":[null,{},{},[]]}`},
		{`{"t":"a<b & \"c\"\n","n":1.50e3}`, `{"t":"a<b & \"c\"\n","n":1.50e3}`},
		{`{"seq":0,"truncated":false,"next_start_line":0,"text":""}`, `{"seq":0,"next_start_line":0}`},
		{`{}`, `{}`},
		{`{"a":null}`, `{}`},
		{`[1,{"a":[]}]`, `[1,{}]`},
		{`"text"`, `"text"`},
	} {
		if got := string(prune([]byte(c.in))); got != c.want {
			t.Errorf("prune(%s) = %s, want %s", c.in, got, c.want)
		}
	}
}

// task_export answers {"export":{"ops":[...]}}: the cap finds the list one object down,
// says "export.ops" in _truncated, and next_skip walks every op.
func TestMCPTaskExportFit(t *testing.T) {
	const n = 64
	ex := &taskv1.TaskExport{Format: "ahto.task.v1", PeerId: "peer"}
	for i := range n {
		ex.Ops = append(ex.Ops, &taskv1.Op{OpId: fmt.Sprintf("op-%03d-%s", i, strings.Repeat("a", 50)), PeerId: "peer", Seq: int64(i), Hlc: "h", TaskId: "t", Body: strings.Repeat("b", 300)})
	}
	raw, err := mcpJSON(dynamic(t, &taskv1.ExportResponse{Export: ex}))
	if err != nil {
		t.Fatal(err)
	}
	raw = prune(raw)
	if len(raw) < 20000 {
		t.Fatalf("the export is only %d bytes", len(raw))
	}
	seen := 0
	for skip := 0; ; {
		part := fit(raw, 2048, skip)
		var got struct {
			Export struct {
				Format string `json:"format"`
				Ops    []struct {
					Seq string `json:"seq"`
				} `json:"ops"`
			} `json:"export"`
			Cut *Truncated `json:"_truncated"`
		}
		if err := json.Unmarshal(part, &got); err != nil {
			t.Fatalf("skip %d: %v %s", skip, err, part)
		}
		if len(part) > 2048 || got.Export.Format != "ahto.task.v1" || len(got.Export.Ops) == 0 {
			t.Fatalf("skip %d: %d bytes over the cap of 2048", skip, len(part))
		}
		c := got.Cut
		if c == nil || c.Field != "export.ops" || c.Unit != "items" || c.Total != n || c.Skipped != skip || c.Returned != len(got.Export.Ops) {
			t.Fatalf("skip %d: _truncated %+v", skip, c)
		}
		for _, o := range got.Export.Ops {
			if o.Seq != fmt.Sprint(seen) {
				t.Fatalf("op %s is not op %d", o.Seq, seen)
			}
			seen++
		}
		if c.NextSkip == 0 {
			break
		}
		skip = c.NextSkip
	}
	if seen != n {
		t.Errorf("read %d ops of %d", seen, n)
	}
	// A skip past the total answers no op, says so, and ends the walk.
	part := fit(raw, 2048, n+5)
	var past struct {
		Export struct {
			Ops []json.RawMessage `json:"ops"`
		} `json:"export"`
		Cut *Truncated `json:"_truncated"`
	}
	if err := json.Unmarshal(part, &past); err != nil {
		t.Fatalf("skip past the end: %v %s", err, part)
	}
	if c := past.Cut; len(part) > 2048 || len(past.Export.Ops) != 0 || c == nil || c.Total != n || c.Skipped != n || c.Returned != 0 || c.NextSkip != 0 {
		t.Errorf("skip past the end: %d bytes, _truncated %+v", len(part), past.Cut)
	}
}

// An item larger than the cap still comes back, alone, so that next_skip moves on and
// the walk ends; the answer is then over the cap.
func TestMCPFitItemOverCap(t *testing.T) {
	const n = 5
	ex := &taskv1.TaskExport{Format: "ahto.task.v1", PeerId: "peer"}
	for i := range n {
		ex.Ops = append(ex.Ops, &taskv1.Op{OpId: fmt.Sprintf("op-%d", i), Seq: int64(i), Body: strings.Repeat("b", 1500)})
	}
	raw, err := mcpJSON(dynamic(t, &taskv1.ExportResponse{Export: ex}))
	if err != nil {
		t.Fatal(err)
	}
	raw = prune(raw)
	seen := 0
	for skip := 0; seen <= n; {
		part := fit(raw, 1024, skip)
		var got struct {
			Export struct {
				Ops []struct {
					Seq string `json:"seq"`
				} `json:"ops"`
			} `json:"export"`
			Cut *Truncated `json:"_truncated"`
		}
		if err := json.Unmarshal(part, &got); err != nil {
			t.Fatalf("skip %d: %v", skip, err)
		}
		if c := got.Cut; c == nil || len(got.Export.Ops) != 1 || c.Returned != 1 || c.Skipped != skip || got.Export.Ops[0].Seq != fmt.Sprint(seen) {
			t.Fatalf("skip %d: %d ops, _truncated %+v", skip, len(got.Export.Ops), got.Cut)
		}
		seen++
		if got.Cut.NextSkip == 0 {
			break
		}
		if got.Cut.NextSkip != skip+1 {
			t.Fatalf("skip %d: next_skip %d does not move on by one", skip, got.Cut.NextSkip)
		}
		skip = got.Cut.NextSkip
	}
	if seen != n {
		t.Errorf("read %d ops of %d", seen, n)
	}
}

// A list beside the cut one in the same object is cut too, and left out of a page after
// the first, with "also" saying so.
func TestMCPFitInnerSideList(t *testing.T) {
	var ops, tags []string
	for i := range 40 {
		ops = append(ops, fmt.Sprintf(`{"n":%d,"p":"%s"}`, i, strings.Repeat("o", 100)))
	}
	for i := range 100 {
		tags = append(tags, fmt.Sprintf(`"tag-%03d-%s"`, i, strings.Repeat("t", 20)))
	}
	raw := []byte(`{"export":{"ops":[` + strings.Join(ops, ",") + `],"tags":[` + strings.Join(tags, ",") + `]}}`)
	for _, skip := range []int{0, 5} {
		part := fit(raw, 2048, skip)
		var got struct {
			Export struct {
				Ops  []json.RawMessage `json:"ops"`
				Tags []string          `json:"tags"`
			} `json:"export"`
			Cut *Truncated `json:"_truncated"`
		}
		if err := json.Unmarshal(part, &got); err != nil {
			t.Fatalf("skip %d: %v %s", skip, err, part)
		}
		c := got.Cut
		if len(part) > 2048 || c == nil || c.Field != "export.ops" || len(got.Export.Ops) == 0 {
			t.Fatalf("skip %d: %d bytes, _truncated %+v", skip, len(part), c)
		}
		if len(c.Also) != 1 || c.Also[0].Field != "export.tags" || c.Also[0].Total != 100 || c.Hint == "" {
			t.Fatalf("skip %d: also %+v hint %q", skip, c.Also, c.Hint)
		}
		if skip == 0 && (len(got.Export.Tags) == 0 || len(got.Export.Tags) >= 100 || c.Also[0].Returned != len(got.Export.Tags)) {
			t.Errorf("first page: %d tags, also %+v", len(got.Export.Tags), c.Also)
		}
		if skip > 0 && (len(got.Export.Tags) != 0 || c.Also[0].Returned != 0) {
			t.Errorf("page after the first repeats %d tags", len(got.Export.Tags))
		}
	}
}

// function_list answers functions and facets: a small cap cuts the functions and, since
// the facets alone would hold the answer far over it, the facets too, and says so.
func TestMCPFunctionListFit(t *testing.T) {
	const n = 30
	var fns []*functionv1.FunctionInfo
	var facets []*functionv1.Facet
	for i := range n {
		fns = append(fns, &functionv1.FunctionInfo{Name: fmt.Sprintf("fn%02d", i), Title: "T", Description: strings.Repeat("d", 200), Kind: "builtin"})
	}
	for i := range 150 {
		facets = append(facets, &functionv1.Facet{Field: "tag", Value: fmt.Sprintf("value-%03d", i), Count: 1})
	}
	raw, err := mcpJSON(dynamic(t, &functionv1.ListResponse{Functions: fns, Facets: facets}))
	if err != nil {
		t.Fatal(err)
	}
	raw = prune(raw)
	seen := 0
	for skip := 0; ; {
		part := fit(raw, 2000, skip)
		var got struct {
			Functions []struct {
				Name string `json:"name"`
			} `json:"functions"`
			Facets []json.RawMessage `json:"facets"`
			Cut    *Truncated        `json:"_truncated"`
		}
		if err := json.Unmarshal(part, &got); err != nil {
			t.Fatalf("skip %d: %v %s", skip, err, part)
		}
		c := got.Cut
		if len(part) > 2000 || c == nil || c.Field != "functions" || c.Total != n || c.Skipped != skip || c.Returned != len(got.Functions) || len(got.Functions) == 0 {
			t.Fatalf("skip %d: %d bytes, _truncated %+v", skip, len(part), c)
		}
		if len(c.Also) != 1 || c.Also[0].Field != "facets" || c.Also[0].Total != 150 || c.Also[0].Returned >= 150 || c.Hint == "" {
			t.Fatalf("skip %d: also %+v hint %q", skip, c.Also, c.Hint)
		}
		if len(got.Facets) != c.Also[0].Returned || (skip > 0 && len(got.Facets) != 0) {
			t.Fatalf("skip %d: %d facets, also %+v", skip, len(got.Facets), c.Also)
		}
		for _, f := range got.Functions {
			if f.Name != fmt.Sprintf("fn%02d", seen) {
				t.Fatalf("function %s is not %d", f.Name, seen)
			}
			seen++
		}
		if c.NextSkip == 0 {
			break
		}
		skip = c.NextSkip
	}
	if seen != n {
		t.Errorf("read %d functions of %d", seen, n)
	}
}

// The columns of a rows answer are never cut, even when they alone are over half the cap:
// rows without their columns cannot be read.
func TestMCPFitWideColumns(t *testing.T) {
	var cols, rows []string
	for i := range 60 {
		cols = append(cols, fmt.Sprintf(`"column_%02d_%s"`, i, strings.Repeat("c", 12)))
	}
	for i := range 50 {
		rows = append(rows, fmt.Sprintf(`[%d,"%s"]`, i, strings.Repeat("r", 60)))
	}
	raw := []byte(`{"columns":[` + strings.Join(cols, ",") + `],"rows":[` + strings.Join(rows, ",") + `]}`)
	seen := 0
	for skip := 0; ; {
		part := fit(raw, 2048, skip)
		var got struct {
			Columns []string            `json:"columns"`
			Rows    [][]json.RawMessage `json:"rows"`
			Cut     *Truncated          `json:"_truncated"`
		}
		if err := json.Unmarshal(part, &got); err != nil {
			t.Fatalf("skip %d: %v %s", skip, err, part)
		}
		if len(got.Columns) != 60 || len(got.Rows) == 0 || got.Cut == nil || got.Cut.Field != "rows" {
			t.Fatalf("skip %d: %d columns, %d rows, _truncated %+v", skip, len(got.Columns), len(got.Rows), got.Cut)
		}
		if len(got.Cut.Also) != 0 {
			t.Errorf("skip %d: columns reported cut: %+v", skip, got.Cut.Also)
		}
		seen += len(got.Rows)
		if got.Cut.NextSkip == 0 {
			break
		}
		skip = got.Cut.NextSkip
	}
	if seen != 50 {
		t.Errorf("read %d rows of 50", seen)
	}
}

// The core view's source_run_query note lists tables and columns so an agent skips
// source_get_schema; every one they name must be a column of that lake table, and the
// columns path_changes lists after "the same rows with" must be its own.
func TestCoreInstructionsSchema(t *testing.T) {
	has := func(table, col string) bool {
		cols, err := lake.Columns(table)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range cols {
			if c.Name == col {
				return true
			}
		}
		return false
	}
	lists := regexp.MustCompile(`(\w+)\(([^)]*)\)`).FindAllStringSubmatch(coreDescriptions["source_run_query"], -1)
	if len(lists) < 5 {
		t.Fatalf("tables listed: %v", lists)
	}
	check := func(table, list string) {
		for _, f := range strings.Split(list, ",") {
			col := strings.Fields(f)[0]
			if !has(table, col) {
				t.Errorf("%s has no column %q", table, col)
			}
		}
	}
	for _, m := range lists {
		if m[1] == "commits_of" { // a table macro over commits, named with its arguments
			continue
		}
		check(m[1], m[2])
	}
	_, rest, ok := strings.Cut(coreDescriptions["source_run_query"], "path_changes: changes plus ")
	if !ok {
		t.Fatal("no path_changes list")
	}
	list, _, _ := strings.Cut(rest, ";")
	check("path_changes", list)
}

// Every core description is about a tool the core view lists, and replaces its description
// without changing the tool the full list serves.
func TestCoreNotes(t *testing.T) {
	for name := range coreDescriptions {
		if !slices.Contains(coreTools, name) {
			t.Errorf("note for %s, which the core view does not list", name)
		}
	}
	full := &mcp.Tool{Name: "source_get_blame", Description: "Says who."}
	got := coreTool(full)
	if got.Description != coreDescriptions["source_get_blame"] || full.Description != "Says who." {
		t.Errorf("coreTool: %q, full %q", got.Description, full.Description)
	}
	// The core view answers the first test's questions (Study 0009) in one call each, as the
	// full instructions do: it names the built-in and its argument.
	for _, hint := range []string{"explain_symbol, explain_change, impact, relevant_tests and hot_files", "exported_api with args.container",
		"language_breakdown with args.path"} {
		if !strings.Contains(coreDescriptions["function_call"], hint) {
			t.Errorf("function_call's core note lacks %q", hint)
		}
	}
	if other := (&mcp.Tool{Name: "source_get_tree"}); coreTool(other) != other {
		t.Error("coreTool changed a tool with no note")
	}
}

// A core view lists describe_tools, which names the tools it leaves out, and what it says
// of its tools stays small: a client sends the whole tool list with every turn of a
// conversation. The bare /mcp is the core view.
func TestMCPCoreList(t *testing.T) {
	_, url := serve(t, Settings{})
	for _, q := range []string{"/mcp?tools=core", "/mcp", "/mcp?tools=all"} {
		if names := toolNames(t, connectTo(t, url+q)); !slices.Contains(names, DescribeTools) {
			t.Errorf("%s lacks %s: %v", q, DescribeTools, names)
		}
	}
	for _, name := range []string{"source_get_schema", "function_list"} {
		if (view{core: true}).has(name) {
			t.Errorf("core view has %s", name)
		}
	}
	n := len(coreInstructions)
	for _, note := range coreDescriptions {
		n += len(note)
	}
	// 2345: the notes of source_get_file_summary (with its per-language split), source_get_commit and the schema (commits_of's columns), which the core view lists.
	t.Logf("core instructions and notes: %d bytes", n)
	if budget := 2345; n > budget {
		t.Errorf("core instructions and notes are %d bytes, over %d", n, budget)
	}
}

// An MCP call of an authors_only blame with no limit gets 10; one that names a limit, or
// is not authors_only, is left as it is (gRPC and REST never go through mcpDefaults).
func TestMCPBlameDefault(t *testing.T) {
	for _, c := range []struct {
		in   *sourcev1.GetBlameRequest
		want int32
	}{
		{&sourcev1.GetBlameRequest{AuthorsOnly: true}, 10},
		{&sourcev1.GetBlameRequest{AuthorsOnly: true, Limit: 3}, 3},
		{&sourcev1.GetBlameRequest{}, 0},
	} {
		mcpDefaults(c.in, true)
		if c.in.GetLimit() != c.want {
			t.Errorf("limit of %v = %d, want %d", c.in, c.in.GetLimit(), c.want)
		}
	}
}

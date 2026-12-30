package source

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/git/gittest"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/inproc"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/protocol"
)

// The answers an MCP client reads in place of a file or a schema (atlas/studies/0009).

func TestFileText(t *testing.T) {
	t.Parallel()
	data := []byte("one\ntwo\nthree\n")
	for _, c := range []struct {
		start, end int
		want       string
	}{{0, 0, "one\ntwo\nthree\n"}, {2, 0, "two\nthree\n"}, {1, 2, "one\ntwo\n"}, {3, 9, "three\n"}} {
		if text, bin, total, cut := fileText(data, c.start, c.end, nil); text != c.want || bin || total != 3 || cut != 0 {
			t.Errorf("lines %d to %d: %q %v %d %v, want %q", c.start, c.end, text, bin, total, cut, c.want)
		}
	}
	if text, _, total, _ := fileText([]byte("no newline"), 0, 0, nil); text != "no newline" || total != 1 {
		t.Errorf("a last line without a newline: %q %d", text, total)
	}
	if _, _, total, _ := fileText(nil, 0, 0, nil); total != 0 {
		t.Errorf("an empty file has %d lines", total)
	}
	if text, bin, _, _ := fileText([]byte("a\x00b"), 0, 0, nil); !bin || text != "" {
		t.Errorf("binary: %q %v", text, bin)
	}
	big := bytes.Repeat([]byte(strings.Repeat("x", 1023)+"\n"), 300)
	if text, _, total, next := fileText(big, 0, 0, nil); next != 257 || total != 300 || len(text) != maxText {
		t.Errorf("a big file: %d bytes, %d lines, next %d", len(text), total, next)
	}
	// Past 2000 lines the answer stops, and next_start_line reads on to the end.
	long := bytes.Repeat([]byte("l\n"), 4500)
	text, _, total, next := fileText(long, 0, 0, nil)
	if next != 2001 || total != 4500 || len(text) != 2*maxLines {
		t.Errorf("a long file: %d bytes, %d lines, next %d", len(text), total, next)
	}
	if text, _, _, next = fileText(long, 4001, 0, nil); next != 0 || len(text) != 1000 {
		t.Errorf("its last part: %d bytes, next %d", len(text), next)
	}
	// A match gives only the lines it matches, numbered as grep -n prints them, within the
	// range; the 2000 lines count those given, not those read.
	code := []byte("pub fn a() {}\nfn b() {}\r\n    pub fn c() {}\npub(crate) fn d() {}\n")
	if text, _, total, next := fileText(code, 0, 0, regexp.MustCompile(`^\s*pub fn`)); text != "1:pub fn a() {}\n3:    pub fn c() {}\n" || total != 4 || next != 0 {
		t.Errorf("a match: %q, %d lines, next %d", text, total, next)
	}
	if text, _, _, _ := fileText(code, 2, 3, regexp.MustCompile(`fn`)); text != "2:fn b() {}\r\n3:    pub fn c() {}\n" {
		t.Errorf("a match within lines 2 to 3: %q", text)
	}
	if text, _, _, next := fileText(code, 0, 0, regexp.MustCompile(`nothing`)); text != "" || next != 0 {
		t.Errorf("no line matches: %q, next %d", text, next)
	}
	if text, _, _, next := fileText(long, 0, 0, regexp.MustCompile(`l`)); next != 2001 || !strings.HasSuffix(text, "\n2000:l\n") {
		t.Errorf("a match on a long file: next %d, ends %q", next, text[max(0, len(text)-12):])
	}
	if text, _, _, next := fileText(append(long, "m\n"...), 0, 0, regexp.MustCompile(`m`)); next != 0 || text != "4501:m\n" {
		t.Errorf("a match past line 2000: %q, next %d", text, next)
	}
}

func TestGetSchema(t *testing.T) {
	t.Parallel()
	s := &Server{}
	all, err := s.GetSchema(t.Context(), &sourcev1.GetSchemaRequest{})
	if err != nil || len(all.GetTables()) != len(lake.Tables) {
		t.Fatalf("GetSchema: %d tables, %v; want %d", len(all.GetTables()), err, len(lake.Tables))
	}
	one, err := s.GetSchema(t.Context(), &sourcev1.GetSchemaRequest{Table: "commits"})
	if err != nil || len(one.GetTables()) != 1 {
		t.Fatalf("GetSchema commits: %v %v", one, err)
	}
	if c := one.GetTables()[0].GetColumns()[0]; c.GetName() != "commit_oid" || c.GetType() != "VARCHAR" || c.GetDescription() == "" {
		t.Errorf("GetSchema commits, first column: %v", c)
	}
	// Several tables in one call, the way a query that joins them reads them.
	two, err := s.GetSchema(t.Context(), &sourcev1.GetSchemaRequest{Table: "commits, repo_commits"})
	if err != nil || len(two.GetTables()) != 2 || two.GetTables()[0].GetName() != "commits" || two.GetTables()[1].GetName() != "repo_commits" {
		t.Fatalf("GetSchema commits,repo_commits: %v %v", two, err)
	}
	if _, err := s.GetSchema(t.Context(), &sourcev1.GetSchemaRequest{Table: "commits,nope"}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("GetSchema of a known and an unknown table: %v, want InvalidArgument", err)
	}
	// A table named twice is listed once.
	dup, err := s.GetSchema(t.Context(), &sourcev1.GetSchemaRequest{Table: "commits, repo_commits,commits"})
	if err != nil || len(dup.GetTables()) != 2 {
		t.Errorf("GetSchema commits,repo_commits,commits: %d tables, %v, want 2", len(dup.GetTables()), err)
	}
	if _, err := s.GetSchema(t.Context(), &sourcev1.GetSchemaRequest{Table: "nope"}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("GetSchema of no table: %v, want InvalidArgument", err)
	}
}

// Over MCP, get_file and get_blame page by lines: every answer fits max_bytes, says
// truncated and next_start_line, and reading on from next_start_line reaches the end
// with every line once (atlas/studies/0011, the retest of 2026-11-27).
func TestMCPLinePages(t *testing.T) {
	t.Parallel()
	w := gittest.Init(t)
	lines := make([]string, 300)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %03d %s\n", i+1, strings.Repeat("x", 90))
	}
	gittest.Commit(t, w, "big.txt", strings.Join(lines, ""), "first")
	for k := range 6 { // six more commits, each owning every sixth line: many blame hunks
		for i := k; i < len(lines); i += 6 {
			lines[i] = fmt.Sprintf("line %03d v%d %s\n", i+1, k, strings.Repeat("y", 88))
		}
		gittest.Commit(t, w, "big.txt", strings.Join(lines, ""), fmt.Sprintf("change %d", k))
	}
	gittest.Git(t, w, "tag", "v1") // the crawl fetches tags too
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w, false)
	f := serveSettings(t, w, s)
	session := mcpSession(t, f.url, "", nil)

	const maxBytes = 4096
	call := func(tool string, args map[string]any) []byte {
		t.Helper()
		res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil || len(res.Content) == 0 {
			t.Fatalf("%s %v: %v", tool, args, err)
		}
		out := []byte(res.Content[0].(*mcp.TextContent).Text)
		if res.IsError {
			t.Fatalf("%s %v: %s", tool, args, out)
		}
		return out
	}
	type page struct {
		Text          string `json:"text"`
		TotalLines    int    `json:"total_lines"`
		Truncated     bool   `json:"truncated"`
		NextStartLine int    `json:"next_start_line"`
		Hunks         []struct {
			Line  int `json:"line"`
			Lines int `json:"lines"`
		} `json:"hunks"`
		Cut json.RawMessage `json:"_truncated"`
	}
	read := func(tool string, args map[string]any, got func(p page, start int)) int {
		parts := 0
		for start := 1; ; parts++ {
			args["start_line"], args["max_bytes"] = start, maxBytes
			raw := call(tool, args)
			var p page
			if err := json.Unmarshal(raw, &p); err != nil || len(raw) > maxBytes || p.Cut != nil || p.TotalLines != 300 || parts > 100 {
				t.Fatalf("%s from line %d: %d bytes, %v, %.200s", tool, start, len(raw), err, raw)
			}
			got(p, start)
			if !p.Truncated {
				return parts + 1
			}
			if p.NextStartLine <= start {
				t.Fatalf("%s from line %d: next_start_line %d", tool, start, p.NextStartLine)
			}
			start = p.NextStartLine
		}
	}

	var text strings.Builder
	parts := read("source_get_file", map[string]any{"path": "big.txt", "content": true}, func(p page, _ int) { text.WriteString(p.Text) })
	if text.String() != strings.Join(lines, "") || parts < 5 {
		t.Errorf("get_file in %d parts: %d bytes, want %d", parts, text.Len(), len(strings.Join(lines, "")))
	}
	next := 1
	parts = read("source_get_blame", map[string]any{"path": "big.txt"}, func(p page, start int) {
		for _, h := range p.Hunks {
			if h.Line != next || h.Lines < 1 {
				t.Fatalf("blame from line %d: a hunk at %d of %d lines, want line %d", start, h.Line, h.Lines, next)
			}
			next += h.Lines
		}
	})
	if next != 301 || parts < 5 {
		t.Errorf("get_blame in %d parts reached line %d", parts, next)
	}

	// Both tools take no skip: it is not in their full schema (the brief list, the default,
	// leaves max_bytes and skip out of every tool), and a call with it is refused.
	full := mcpSession(t, f.url, "?tools=full", nil)
	tools, err := full.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"source_get_file", "source_get_blame", "source_list_authors"} {
		i := slices.IndexFunc(tools.Tools, func(tl *mcp.Tool) bool { return tl.Name == name })
		if i < 0 {
			t.Fatalf("no tool %s", name)
		}
		schema, _ := json.Marshal(tools.Tools[i].InputSchema)
		if hasSkip := strings.Contains(string(schema), `"skip"`); hasSkip != (name == "source_list_authors") {
			t.Errorf("%s: skip in its schema is %v", name, hasSkip)
		}
	}
	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "source_get_file", Arguments: map[string]any{"path": "big.txt", "skip": 3}})
	if err != nil || !res.IsError {
		t.Errorf("get_file with skip: %v %v", res, err)
	}

	// The resources: the schema, the skill (src/protocol/mcpskills.go), and a file by
	// ahto://{repo}/{commit}/{+path}, on the brief and the full server. The file is whole: a
	// resource is not cut by max_bytes, only by get_file's own caps (TestFileText), which
	// _meta then says.
	for _, s := range []*mcp.ClientSession{session, full} {
		rs, err := s.ListResources(t.Context(), nil)
		var uris []string
		for _, r := range rs.Resources {
			uris = append(uris, r.URI)
		}
		slices.Sort(uris)
		if err != nil || strings.Join(uris, " ") != "ahto://schema skill://ahto-mcp/SKILL.md" {
			t.Fatalf("resources/list: %q %v", uris, err)
		}
		ts, err := s.ListResourceTemplates(t.Context(), nil)
		if err != nil || len(ts.ResourceTemplates) != 1 || ts.ResourceTemplates[0].URITemplate != "ahto://{repo}/{commit}/{+path}" {
			t.Fatalf("resources/templates/list: %v %v", ts, err)
		}
	}
	schema, err := session.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "ahto://schema"})
	if err != nil || len(schema.Contents) != 1 || !strings.Contains(schema.Contents[0].Text, `"commit_oid"`) {
		t.Fatalf("read ahto://schema: %v", err)
	}
	var repos sourcev1.ListRepositoriesResponse
	f.rest(t, "/v1/source/repositories", nil, &repos)
	id := repos.GetRepositories()[0].GetId()
	for _, commit := range []string{"HEAD", "-", "v1"} {
		got, err := session.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "ahto://" + id + "/" + commit + "/big.txt"})
		if err != nil || len(got.Contents) != 1 {
			t.Fatalf("read big.txt at %s: %v", commit, err)
		}
		c := got.Contents[0]
		if c.Text != strings.Join(lines, "") || c.Meta["truncated"] != nil || c.Meta["total_lines"] != float64(300) || c.MIMEType != "text/plain" {
			t.Errorf("big.txt at %s: %d bytes, meta %v", commit, len(c.Text), c.Meta)
		}
	}
	for _, uri := range []string{"ahto://" + id + "/HEAD/nope.txt", "ahto://nope/HEAD/big.txt"} {
		if _, err := session.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: uri}); err == nil {
			t.Errorf("read %s answered", uri)
		}
	}

	// A view pinned to the repository (?pin=1, atlas/rfc/0030) reads its files, has no schema
	// resource, and refuses the tools that read the lake whole or change it.
	pinned := mcpSession(t, f.url, "?tools=full&repo="+id+"&pin=1", nil)
	if got, err := pinned.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "ahto://" + id + "/HEAD/big.txt"}); err != nil || len(got.Contents) != 1 {
		t.Errorf("pinned read of its own file: %v", err)
	}
	if _, err := pinned.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "ahto://nope/HEAD/big.txt"}); err == nil {
		t.Error("pinned read of another repository answered")
	}
	if _, err := pinned.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "ahto://schema"}); err == nil {
		t.Error("pinned read of the schema answered")
	}
	for tool, args := range map[string]map[string]any{
		"source_list_repositories": {}, "source_run_query": {"sql": "select 1"},
		"source_remove_repository": {"repo": id}, "source_sync_repository": {"repo": id},
		"source_get_file": {"repo": "nope", "path": "big.txt"}, "function_call": {"name": "hot_files", "repository": id},
	} {
		if res, err := pinned.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args}); err != nil || !res.IsError {
			t.Errorf("pinned %s: %v %v", tool, res, err)
		}
	}
	if res, err := pinned.CallTool(t.Context(), &mcp.CallToolParams{Name: "source_get_file", Arguments: map[string]any{"path": "big.txt"}}); err != nil || res.IsError {
		t.Errorf("pinned source_get_file: %v %v", res, err)
	}
}

// With function tables in the list, the error names the fn_ tables the lake lacks, each
// once, and not the ones it has or the ordinary tables.
func TestGetSchemaMissingFunctionTables(t *testing.T) {
	t.Parallel()
	f := serveLake(t, activityFixture(t), false)
	_, err := f.srv.GetSchema(t.Context(), &sourcev1.GetSchemaRequest{Table: "commits,fn_b,fn_a,fn_b"})
	if status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), `"fn_b,fn_a"`) || strings.Contains(err.Error(), "commits") {
		t.Errorf("GetSchema with two missing fn_ tables: %v, want InvalidArgument naming fn_b,fn_a once", err)
	}
}

// commit_diff answers through the gateway at its largest max_bytes: the loopback takes a
// message of protocol.MaxBodyBytes, and the cap leaves room for the row around the patch. A
// larger max_bytes is refused with the limit named (issue 1122).
func TestCommitDiffAtItsCapOverMCP(t *testing.T) {
	t.Parallel()
	w := gittest.Init(t)
	gittest.Commit(t, w, "a.txt", "one\n", "root")
	gittest.Commit(t, w, "vendor/big.txt", strings.Repeat("a line of a large vendored file\n", 200_000), "vendor") // 6 MB
	gittest.Git(t, w, "tag", "v1")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w, false)
	f := serveWith(t, w, s, func(src *Server) ([]protocol.Local, []protocol.Surface) {
		fns, err := function.NewServer(function.ServerOptions{Dir: t.TempDir(), Resolve: src.FunctionResolve(), Builtins: src.Builtins(), Logger: zerolog.Nop()})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = fns.Close(t.Context()) })
		local, err := fns.Local()
		if err != nil {
			t.Fatal(err)
		}
		return []protocol.Local{local}, fns.Surfaces()
	})
	var repos sourcev1.ListRepositoriesResponse
	f.rest(t, "/v1/source/repositories", nil, &repos)
	repo := repos.GetRepositories()[0].GetId()
	session := mcpSession(t, f.url, "?tools=full", nil)
	call := func(max int) (string, bool) {
		t.Helper()
		res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "function_call",
			Arguments: map[string]any{"name": "commit_diff", "repository": repo, "args": map[string]any{"max_bytes": max}}})
		if err != nil || len(res.Content) == 0 {
			t.Fatalf("max_bytes %d: %v", max, err)
		}
		return res.Content[0].(*mcp.TextContent).Text, res.IsError
	}
	out, isErr := call(maxPatchCap)
	if isErr || !strings.Contains(out, "diff --git a/vendor/big.txt") || !strings.Contains(out, "true") {
		t.Fatalf("max_bytes %d: error %v, %.300s", maxPatchCap, isErr, out)
	}
	if out, isErr := call(maxPatchCap + 1); !isErr || strings.Contains(out, "received message larger") {
		t.Fatalf("max_bytes above the cap: error %v, %.300s", isErr, out)
	}
}

// commit_diff's largest max_bytes is below the loopback's receive limit: a compile error
// when it is not (the difference of the two would be negative).
const _ = uint(inproc.DefaultMaxRecv - maxPatchCap)

// TestFileTextWalksTheLines: the text is the one that a list of all lines gives, and its memory does not grow with
// their number.
func TestFileTextWalksTheLines(t *testing.T) {
	t.Parallel()
	listed := func(data []byte, start, end int, match *regexp.Regexp) (string, bool, int32, int32) {
		if bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0 {
			return "", true, 0, 0
		}
		lines := bytes.SplitAfter(data, []byte("\n"))
		if n := len(lines); len(lines[n-1]) == 0 {
			lines = lines[:n-1]
		}
		start = max(start, 1)
		if end < 1 || end > len(lines) {
			end = len(lines)
		}
		var b strings.Builder
		given := 0
		for i := start; i <= end; i++ {
			line, num := lines[i-1], ""
			if match != nil {
				if !match.Match(bytes.TrimRight(line, "\r\n")) {
					continue
				}
				num = strconv.Itoa(i) + ":"
			}
			if given == maxLines || b.Len()+len(num)+len(line) > maxText {
				return b.String(), false, int32(len(lines)), int32(i)
			}
			b.WriteString(num)
			b.Write(line)
			given++
		}
		return b.String(), false, int32(len(lines)), 0
	}
	for _, data := range []string{
		"", "\n", "\n\n", "a", "a\n", "a\nb", "a\r\nb\r\n", "\r\n", "a\n\n\nb", "a\x00b\n", "a\n" + strings.Repeat("b", 9000) + "\x00\n",
		strings.Repeat("\n", 3*maxLines), strings.Repeat("ab\n", maxLines) + "c", strings.Repeat(strings.Repeat("x", 1023)+"\n", 300), strings.Repeat("y", maxText+1),
	} {
		for _, r := range [][2]int{{0, 0}, {1, 1}, {2, 0}, {2, 3}, {3, 2}, {0, 1}, {maxLines, 0}, {maxLines + 1, maxLines + 2}, {1 << 20, 0}, {-1, -1}, {1, 1 << 20}} {
			for _, match := range []*regexp.Regexp{nil, regexp.MustCompile("b"), regexp.MustCompile("^$")} {
				text, bin, total, next := fileText([]byte(data), r[0], r[1], match)
				wantText, wantBin, wantTotal, wantNext := listed([]byte(data), r[0], r[1], match)
				if text != wantText || bin != wantBin || total != wantTotal || next != wantNext {
					t.Errorf("%.20q (%d bytes) lines %v match %v: %d bytes, %v, %d, %d; want %d bytes, %v, %d, %d", data, len(data), r, match,
						len(text), bin, total, next, len(wantText), wantBin, wantTotal, wantNext)
				}
			}
		}
	}
}

// TestFileTextTakesNoList is not parallel: it reads what the whole process allocates.
func TestFileTextTakesNoList(t *testing.T) {
	data := bytes.Repeat([]byte("\n"), 1<<20)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	text, _, total, _ := fileText(data, 5, 9, nil)
	runtime.ReadMemStats(&after)
	if text != "\n\n\n\n\n" || total != 1<<20 {
		t.Errorf("%q of %d lines", text, total)
	}
	if n := after.TotalAlloc - before.TotalAlloc; n > 8<<20 { // a list of the lines is 24 MiB
		t.Errorf("%d bytes for five of a million lines", n)
	}
}

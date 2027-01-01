package source

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/rs/zerolog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/syncer"
)

// searchFixture is a small Go repository by three authors whose emails hold words that
// are in no name, so a search that finds them by email shows.
func searchFixture(t *testing.T) string {
	t.Helper()
	return sharedRepo(t, "search", buildSearchFixture)
}

func buildSearchFixture(t *testing.T) string {
	t.Helper()
	w := gittest.Init(t)
	day := time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)
	commit := func(p, content, msg, author, email string) {
		if err := os.MkdirAll(filepath.Join(w, filepath.Dir(p)), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(w, p), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		gittest.Git(t, w, "add", "--", p)
		gittest.Git(t, w, "commit", "-q", "-m", msg, "--author", author+" <"+email+">", "--date", day.Format(time.RFC3339))
		day = day.Add(26 * time.Hour)
	}
	long := strings.Repeat("ü", 450) + " the Needle is here " + strings.Repeat("x", 300) + "\n"
	commit("README.md", "# demo\n\nOpen a conn with OpenConn.\n", "add the readme", "Ana Conn", "ana@secretmail.example")
	commit("net/openConn.go", "package net\n\n// OpenConn opens a conn.\nfunc OpenConn() *Conn { return &Conn{} }\n\n// Conn is a connection.\ntype Conn struct{ open bool }\n\n// Close closes the conn.\nfunc (c *Conn) Close() error { c.open = false; return nil }\n",
		"net: open a conn", "Bo Builder", "bo@hiddenhost.example")
	commit("docs/conn.md", "# conn\n\n"+long, "docs: explain the conn", "Cy", "cy@hiddenhost.example")
	commit("net/reconnect.go", "package net\n\n// Reconnect closes and opens again.\nfunc Reconnect(c *Conn) *Conn { _ = c.Close(); return OpenConn() }\n",
		"net: reconnect after a close error", "Ana Conn", "ana@secretmail.example")
	gittest.Git(t, w, "tag", "v1")
	return w
}

// serveParsed serves w crawled, derived and parsed, as the server's sync leaves a lake.
func serveParsed(t *testing.T, w string) *fixtureServer {
	t.Helper()
	return serveSettings(t, w, parsedLake(t, w))
}

// parsedLake is the settings of a lake crawled from w and parsed, with no server on it.
func parsedLake(t *testing.T, w string) lake.Settings {
	t.Helper()
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w, false)
	l := laketest.OpenWrite(t, s)
	_, _ = syncer.Refresh(t.Context(), l, syncer.RefreshOptions{}, zerolog.Nop())
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return s
}

// hitNames is each hit of a group as one short string.
func hitNames(g *sourcev1.SearchGroup) []string {
	var out []string
	for _, h := range g.GetHits() {
		switch {
		case h.GetFile() != nil:
			out = append(out, h.GetFile().GetPath())
		case h.GetSymbol() != nil:
			s := h.GetSymbol()
			out = append(out, strings.TrimPrefix(s.GetContainer()+"."+s.GetName(), "."))
		case h.GetCommitHit() != nil:
			out = append(out, h.GetCommitHit().GetSubject())
		case h.GetPerson() != nil:
			out = append(out, fmt.Sprintf("%s %d", h.GetPerson().GetName(), h.GetPerson().GetCommits()))
		case h.GetCode() != nil:
			out = append(out, fmt.Sprintf("%s:%d", h.GetCode().GetPath(), h.GetCode().GetLine()))
		}
	}
	return out
}

func TestSearch(t *testing.T) {
	t.Parallel()
	w := searchFixture(t)
	f := serveParsed(t, w)
	head := gittest.Git(t, w, "rev-parse", "HEAD")
	search := func(q url.Values) *sourcev1.SearchResponse {
		t.Helper()
		var got sourcev1.SearchResponse
		f.rest(t, "/v1/source/search", q, &got)
		for _, g := range got.GetGroups() {
			for _, h := range g.GetHits() {
				want := head
				if c := h.GetCommitHit(); c != nil {
					want = c.GetOid()
				}
				if h.GetCommit() != want || h.GetRepo() == "" {
					t.Errorf("%s: hit of %q at %s, want %s", q.Encode(), h.GetRepo(), h.GetCommit(), want)
				}
			}
		}
		return &got
	}
	group := func(r *sourcev1.SearchResponse, kind sourcev1.SearchKind) *sourcev1.SearchGroup {
		t.Helper()
		for _, g := range r.GetGroups() {
			if g.GetKind() == kind {
				return g
			}
		}
		t.Fatalf("no %s group in %v", kind, r)
		return nil
	}

	t.Run("every kind ranked", func(t *testing.T) {
		r := search(url.Values{"text": {"Conn"}})
		var kinds []sourcev1.SearchKind
		for _, g := range r.GetGroups() {
			kinds = append(kinds, g.GetKind())
		}
		if !slices.Equal(kinds, searchKinds) {
			t.Errorf("groups %v, want %v", kinds, searchKinds)
		}
		checks := []struct {
			kind  sourcev1.SearchKind
			want  []string
			total int64
		}{
			// conn.md starts with the text; openConn.go has it at a word start (the C);
			// reconnect.go has it inside a word.
			{sourcev1.SearchKind_SEARCH_KIND_FILE, []string{"docs/conn.md", "net/openConn.go", "net/reconnect.go"}, 3},
			// Conn is the whole name; Conn.Close starts with it; OpenConn has it at a word
			// start; Reconnect has it inside a word.
			{sourcev1.SearchKind_SEARCH_KIND_SYMBOL, []string{"Conn", "Conn.Close", "Conn.open", "OpenConn", "Reconnect"}, 5},
			// Newest first.
			{sourcev1.SearchKind_SEARCH_KIND_COMMIT, []string{"net: reconnect after a close error", "docs: explain the conn", "net: open a conn"}, 3},
			{sourcev1.SearchKind_SEARCH_KIND_PERSON, []string{"Ana Conn 2"}, 1},
		}
		for _, c := range checks {
			g := group(r, c.kind)
			if got := hitNames(g); !slices.Equal(got, c.want) || g.GetTotal() != c.total || g.GetMore() {
				t.Errorf("%s: %q total %d more %v, want %q total %d", c.kind, got, g.GetTotal(), g.GetMore(), c.want, c.total)
			}
		}
		if p := group(r, sourcev1.SearchKind_SEARCH_KIND_PERSON).GetHits()[0].GetPerson(); p.GetLastTime().AsTime().Year() != 2026 {
			t.Errorf("person last time %v", p.GetLastTime())
		}
		// The code lines are what git grep finds, words at a word start first.
		code := group(r, sourcev1.SearchKind_SEARCH_KIND_CODE)
		want := strings.Split(gittest.Git(t, w, "grep", "-i", "-F", "-n", "-I", "-e", "conn", head, "--"), "\n")
		if int(code.GetTotal()) != len(want) || code.GetMore() || len(code.GetHits()) != searchLimit {
			t.Errorf("code: total %d more %v hits %d, want total %d", code.GetTotal(), code.GetMore(), len(code.GetHits()), len(want))
		}
		lastRank := query.RankExact
		for _, h := range code.GetHits() {
			c := h.GetCode()
			line := fmt.Sprintf("%s:%s:%d:%s", head, c.GetPath(), c.GetLine(), c.GetText())
			if !slices.Contains(want, line) {
				t.Errorf("code hit %q is not a git grep line", line)
			}
			rank := newCodeMatcher([]string{"conn"}).rank(c.GetText())
			if rank < lastRank {
				t.Errorf("code hit %s:%d of rank %d after rank %d", c.GetPath(), c.GetLine(), rank, lastRank)
			}
			lastRank = rank
			runes := []rune(c.GetText())
			if len(c.GetRanges()) == 0 {
				t.Errorf("code hit %s:%d has no ranges", c.GetPath(), c.GetLine())
			}
			for _, rg := range c.GetRanges() {
				if s := string(runes[rg.GetStart():rg.GetEnd()]); !strings.EqualFold(s, "conn") {
					t.Errorf("code hit %s:%d range %v is %q", c.GetPath(), c.GetLine(), rg, s)
				}
			}
		}
	})

	t.Run("words, kinds and limit", func(t *testing.T) {
		// Two words: both must match, in any order.
		r := search(url.Values{"text": {"error  CLOSE"}, "kinds": {"SEARCH_KIND_CODE", "SEARCH_KIND_COMMIT"}})
		if len(r.GetGroups()) != 2 || r.GetGroups()[0].GetKind() != sourcev1.SearchKind_SEARCH_KIND_COMMIT {
			t.Fatalf("groups %v, want COMMIT then CODE", r.GetGroups())
		}
		if got := hitNames(r.GetGroups()[0]); !slices.Equal(got, []string{"net: reconnect after a close error"}) {
			t.Errorf("commits %q", got)
		}
		if got := hitNames(r.GetGroups()[1]); !slices.Equal(got, []string{"net/openConn.go:10"}) {
			t.Errorf("code %q", got)
		}
		// A limit of 1 keeps the total.
		r = search(url.Values{"text": {"conn"}, "kinds": {"SEARCH_KIND_SYMBOL"}, "limit": {"1"}})
		if g := r.GetGroups()[0]; len(g.GetHits()) != 1 || g.GetTotal() != 5 || hitNames(g)[0] != "Conn" {
			t.Errorf("limit 1: %v", g)
		}
		// A symbol's start_line is its declaration's line, after its doc comment: type Conn
		// is on line 7, its doc on line 6.
		if l := r.GetGroups()[0].GetHits()[0].GetSymbol().GetStartLine(); l != 7 {
			t.Errorf("Conn start_line = %d, want 7, the type line", l)
		}
		// It carries that line as written, so the declaration needs no file read.
		if l := r.GetGroups()[0].GetHits()[0].GetSymbol().GetLine(); l != "type Conn struct{ open bool }" {
			t.Errorf("Conn line = %q, want the type line", l)
		}
		// The start of a commit id finds that commit first.
		r = search(url.Values{"text": {head[:8]}, "kinds": {"SEARCH_KIND_COMMIT"}})
		if g := r.GetGroups()[0]; g.GetTotal() != 1 || g.GetHits()[0].GetCommitHit().GetOid() != head {
			t.Errorf("commit id: %v", g)
		}
		// The repository by name, and an empty text that finds nothing.
		var repos sourcev1.ListRepositoriesResponse
		f.rest(t, "/v1/source/repositories", nil, &repos)
		r = search(url.Values{"text": {"reconnect"}, "repo": {repos.GetRepositories()[0].GetId()}, "kinds": {"SEARCH_KIND_FILE"}})
		if got := hitNames(r.GetGroups()[0]); !slices.Equal(got, []string{"net/reconnect.go"}) {
			t.Errorf("by repo %q", got)
		}
		r = search(url.Values{"text": {"   "}})
		for _, g := range r.GetGroups() {
			if g.GetTotal() != 0 || len(g.GetHits()) != 0 {
				t.Errorf("empty text: %v", g)
			}
		}
	})

	t.Run("no emails", func(t *testing.T) {
		for _, text := range []string{"secretmail", "hiddenhost", "ana@secretmail.example", "example"} {
			resp, body := f.get(t, "/v1/source/search?"+url.Values{"text": {text}}.Encode())
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("%q: %d %s", text, resp.StatusCode, body)
			}
			for _, leak := range []string{"secretmail", "hiddenhost", "@"} {
				if strings.Contains(string(body), leak) {
					t.Errorf("search %q answers %q: %s", text, leak, body)
				}
			}
		}
		r := search(url.Values{"text": {"Conn"}, "kinds": {"SEARCH_KIND_PERSON"}})
		if body := fmt.Sprint(r); strings.Contains(body, "@") {
			t.Errorf("a person carries an email: %s", body)
		}
	})

	t.Run("long line cut", func(t *testing.T) {
		r := search(url.Values{"text": {"needle"}, "kinds": {"SEARCH_KIND_CODE"}})
		hits := r.GetGroups()[0].GetHits()
		if len(hits) != 1 {
			t.Fatalf("needle: %v", r)
		}
		c := hits[0].GetCode()
		runes := []rune(c.GetText())
		if !c.GetCut() || len(runes) != codeWidth || len(c.GetRanges()) != 1 || !utf8.ValidString(c.GetText()) {
			t.Fatalf("cut %v, %d code points, ranges %v", c.GetCut(), len(runes), c.GetRanges())
		}
		if rg := c.GetRanges()[0]; string(runes[rg.GetStart():rg.GetEnd()]) != "Needle" {
			t.Errorf("range %v is %q", rg, string(runes[rg.GetStart():rg.GetEnd()]))
		}
	})

	t.Run("partial when the time runs out", func(t *testing.T) {
		// git grep, which runs for a word outside ASCII, gets a budget too short to start:
		// the CODE group says it is partial and names the repository, and the other kinds
		// are whole.
		r := search(url.Values{"text": {"ü"}, "timeout": {"0.000000001s"}})
		code := group(r, sourcev1.SearchKind_SEARCH_KIND_CODE)
		if !code.GetPartial() || len(code.GetPartialRepos()) != 1 || code.GetPartialRepos()[0] == "" {
			t.Errorf("code: partial %v repos %q, want partial with the repository", code.GetPartial(), code.GetPartialRepos())
		}
		if g := group(r, sourcev1.SearchKind_SEARCH_KIND_FILE); g.GetPartial() {
			t.Errorf("file: %v", g)
		}
		// A budget long enough is whole again: the partial answer was not cached.
		r = search(url.Values{"text": {"ü"}, "timeout": {"5s"}})
		if code := group(r, sourcev1.SearchKind_SEARCH_KIND_CODE); code.GetPartial() || len(code.GetPartialRepos()) != 0 || code.GetTotal() == 0 {
			t.Errorf("5s: %v", code)
		}
	})

	t.Run("over the maximum is the maximum", func(t *testing.T) {
		if got, err := budgetArg(durationpb.New(time.Minute)); err != nil || got != grepMaxBudget {
			t.Errorf("budgetArg(1m) = %v %v, want %v", got, err, grepMaxBudget)
		}
		if got, err := budgetArg(nil); err != nil || got != grepBudget {
			t.Errorf("budgetArg(nil) = %v %v, want %v", got, err, grepBudget)
		}
		r := search(url.Values{"text": {"conn"}, "limit": {"1000"}})
		for _, g := range r.GetGroups() {
			if len(g.GetHits()) > searchMaxLimit {
				t.Errorf("%v: %d hits, want at most %d", g.GetKind(), len(g.GetHits()), searchMaxLimit)
			}
		}
	})

	t.Run("the code index needs no budget", func(t *testing.T) {
		// Once the head's code index is built, the same budget answers whole from memory.
		st, release, err := f.srv.acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		var repo string
		for id := range st.repos {
			repo = id // the fixture's one repository
		}
		release()
		x := waitCodeIndex(t, f.srv, repo)
		r := search(url.Values{"text": {"conn"}, "timeout": {"0.000000001s"}})
		if code := group(r, sourcev1.SearchKind_SEARCH_KIND_CODE); code.GetPartial() || code.GetTotal() == 0 {
			t.Errorf("code from the index: %v", code)
		}
		// A symbol's declaration line is read from the index's text, with no call to git.
		if b, ok := x.textOf("net/reconnect.go"); !ok || !bytes.HasPrefix(b, []byte("package net\n")) {
			t.Errorf("textOf(net/reconnect.go) = %q, %v", b, ok)
		}
		if _, ok := x.textOf("net/none.go"); ok {
			t.Error("textOf(net/none.go) found a file")
		}
		if _, ok := (*codeIndex)(nil).textOf("net/reconnect.go"); ok {
			t.Error("a nil index found a file")
		}
		r = search(url.Values{"text": {"reconnect"}, "kinds": {"SEARCH_KIND_SYMBOL"}})
		if h := group(r, sourcev1.SearchKind_SEARCH_KIND_SYMBOL).GetHits(); len(h) == 0 || h[0].GetSymbol().GetLine() != "func Reconnect(c *Conn) *Conn { _ = c.Close(); return OpenConn() }" {
			t.Errorf("Reconnect from the index: %v", h)
		}
		// HEAD with no repo is the head of every repository, as no commit is.
		if r := search(url.Values{"text": {"conn"}, "commit": {"HEAD"}}); group(r, sourcev1.SearchKind_SEARCH_KIND_SYMBOL).GetTotal() != 5 {
			t.Errorf("commit HEAD with no repo: %v", r)
		}
	})

	t.Run("at a commit", func(t *testing.T) {
		// The commit before the head has no reconnect.go: its symbols and lines are not
		// found there, and every hit names that commit, not the head.
		prev := gittest.Git(t, w, "rev-parse", "HEAD~1")
		for _, q := range []url.Values{{"text": {"conn"}, "commit": {prev}}, {"text": {"conn"}, "commit": {"HEAD~1"}}} {
			var got sourcev1.SearchResponse
			if resp, body := f.get(t, "/v1/source/search?"+q.Encode()); resp.StatusCode != http.StatusOK {
				if q.Get("commit") == prev {
					t.Fatalf("%s: %d %s", q.Encode(), resp.StatusCode, body)
				}
				continue // a rev other than a ref or an id is refused as in GetFile
			}
			f.rest(t, "/v1/source/search", q, &got)
			for _, g := range got.GetGroups() {
				for _, h := range g.GetHits() {
					if h.GetCommitHit() == nil && h.GetCommit() != prev {
						t.Errorf("%s: hit at %s, want %s", g.GetKind(), h.GetCommit(), prev)
					}
				}
			}
			if s := hitNames(group(&got, sourcev1.SearchKind_SEARCH_KIND_SYMBOL)); slices.Contains(s, "Reconnect") || !slices.Contains(s, "OpenConn") {
				t.Errorf("symbols at %s: %q", prev, s)
			}
			for _, h := range group(&got, sourcev1.SearchKind_SEARCH_KIND_CODE).GetHits() {
				if strings.Contains(h.GetCode().GetPath(), "reconnect") {
					t.Errorf("code at %s found %s", prev, h.GetCode().GetPath())
				}
			}
		}
		if r := search(url.Values{"text": {"conn"}, "commit": {head}}); !slices.Contains(hitNames(group(r, sourcev1.SearchKind_SEARCH_KIND_SYMBOL)), "Reconnect") {
			t.Errorf("at the head id: no Reconnect")
		}
	})

	t.Run("refused", func(t *testing.T) {
		for q, code := range map[string]int{
			"text=a&commit=0000000000000000000000000000000000000000": http.StatusNotFound,
			"text=a&timeout=11s":                   http.StatusOK, // taken as 10 s
			"text=a&timeout=0s":                    http.StatusBadRequest,
			"text=a&limit=101":                     http.StatusOK, // taken as 100
			"text=a&limit=-1":                      http.StatusBadRequest,
			"text=a&kinds=SEARCH_KIND_UNSPECIFIED": http.StatusBadRequest,
			"text=a&repo=nothing-here":             http.StatusNotFound,
		} {
			if resp, body := f.get(t, "/v1/source/search?"+q); resp.StatusCode != code {
				t.Errorf("%s: %d %s, want %d", q, resp.StatusCode, body, code)
			}
		}
	})
}

func TestCodeMatcher(t *testing.T) {
	t.Parallel()
	cases := []struct {
		text   string
		words  []string
		ranges [][2]int32
		rank   int
	}{
		{"openConn(conn)", []string{"conn"}, [][2]int32{{4, 8}, {9, 13}}, query.RankWord},
		{"reconnect", []string{"conn"}, [][2]int32{{2, 6}}, query.RankAny},
		// Ranges are in code points, and overlapping words merge.
		{"ü über ÜBERall", []string{"über", "berall"}, [][2]int32{{2, 6}, {7, 14}}, query.RankAny},
		{"abcd", []string{"abc", "bcd"}, [][2]int32{{0, 4}}, query.RankAny},
	}
	for _, c := range cases {
		m := newCodeMatcher(c.words)
		hit, rank := m.hit(git.GrepLine{Path: "p", Line: 1, Text: c.text}), m.rank(c.text)
		var got [][2]int32
		for _, r := range hit.GetRanges() {
			got = append(got, [2]int32{r.GetStart(), r.GetEnd()})
		}
		if !slices.Equal(got, c.ranges) || rank != c.rank || hit.GetCut() {
			t.Errorf("%q %q: ranges %v rank %d cut %v, want %v rank %d", c.text, c.words, got, rank, hit.GetCut(), c.ranges, c.rank)
		}
	}
	// Invalid UTF-8 is replaced, so the answer always marshals.
	if hit := newCodeMatcher([]string{"conn"}).hit(git.GrepLine{Path: "p\xff", Text: "a\xffconn"}); !utf8.ValidString(hit.GetText()) || !utf8.ValidString(hit.GetPath()) {
		t.Errorf("invalid UTF-8 kept: %q %q", hit.GetPath(), hit.GetText())
	}
}

// TestCodeHitComment: a code hit says when the first match sits in a comment.
func TestCodeHitComment(t *testing.T) {
	t.Parallel()
	cases := []struct {
		path, text string
		want       bool
	}{
		{"coop/consume_budget.rs", "///         tokio::task::consume_budget().await", true},
		{"coop/mod.rs", "    consume_budget().await;", false},
		{"coop/mod.rs", "    run(); // then consume_budget()", true},
		{"coop/mod.rs", "    consume_budget(); // done", false},
		{"coop/mod.rs", "#[cfg(consume_budget)]", false},
		{"a.go", "\t// consume_budget is called", true},
		{"a.go", "\tconsume_budget()", false},
		{"a.py", "    # consume_budget()", true},
		{"a.py", "    consume_budget()", false},
		{"a.c", " * consume_budget()", true},
		{"a.c", "*consume_budget = 1;", false},
		{"a.txt", "// consume_budget", false},
	}
	for _, c := range cases {
		hit := newCodeMatcher([]string{"consume_budget"}).hit(git.GrepLine{Path: c.path, Line: 1, Text: c.text})
		if hit.GetComment() != c.want {
			t.Errorf("%s %q: comment %v, want %v", c.path, c.text, hit.GetComment(), c.want)
		}
	}
}

// TestCodeMatcherMatchesRegexp: the matcher ranks and marks each line as the regexps it
// replaced did (query.WordStart, and (?i) on each word), Unicode case folding included.
func TestCodeMatcherMatchesRegexp(t *testing.T) {
	t.Parallel()
	texts := []string{"", "conn", "openConn(conn)", "reconnect", "OPENCONN", "open_conn", "x1Conn",
		"ü über ÜBERall", "abcd", "a\xffconn", "\xffconn", "KELVIN \u212a ok", "ſtart start", "ΣΊΣΥΦΟΣ σίσυφος ς",
		"İstanbul istanbul", "straße STRASSE ẞ", "fooBar foo_bar 9bar", "éclair Éclair àÉclair", "\ufffdx"}
	words := []string{"conn", "con", "über", "berall", "k", "kelvin", "s", "start", "σίσυφος", "σ", "ς",
		"istanbul", "i̇stanbul", "straße", "ß", "bar", "éclair", "\ufffd", "x", "\u212a"}
	for _, text := range texts {
		for _, w := range words {
			m := newCodeMatcher([]string{w})
			start := regexp.MustCompile(query.WordStart(w))
			want := query.RankAny
			if start.MatchString(text) {
				want = query.RankWord
			}
			if got := m.rank(text); got != want {
				t.Errorf("rank %q in %q: %d, want %d", w, text, got, want)
			}
			valid := strings.ToValidUTF8(text, "\uFFFD")
			var wantR [][2]int
			for _, x := range regexp.MustCompile(`(?i)`+regexp.QuoteMeta(w)).FindAllStringIndex(valid, -1) {
				wantR = append(wantR, [2]int{utf8.RuneCountInString(valid[:x[0]]), utf8.RuneCountInString(valid[:x[1]])})
			}
			var gotR [][2]int
			for _, r := range m.hit(git.GrepLine{Text: text}).GetRanges() {
				gotR = append(gotR, [2]int{int(r.GetStart()), int(r.GetEnd())})
			}
			if wantR = mergeRanges(wantR); !slices.Equal(gotR, wantR) {
				t.Errorf("ranges of %q in %q: %v, want %v", w, text, gotR, wantR)
			}
		}
	}
}

func TestLineOf(t *testing.T) {
	data := []byte("one\n\t  two  \nthree")
	long := strings.Repeat("é", maxDeclLine) // two bytes a rune: the cut lands mid-rune
	for _, c := range []struct {
		data []byte
		n    int
		want string
	}{
		{data, 1, "one"}, {data, 2, "two"}, {data, 3, "three"}, {data, 4, ""}, {nil, 1, ""},
		{[]byte("a\n\xff\xfe\n"), 2, ""},
		{[]byte(long), 1, strings.Repeat("é", maxDeclLine/2)},
	} {
		if got := lineOf(c.data, c.n); got != c.want {
			t.Errorf("lineOf(%q, %d) = %q, want %q", c.data, c.n, got, c.want)
		}
	}
}

// TestSearchPathAndOrMatchesGitGrep: a search in one file or folder, and with a|b, gives the
// lines git grep gives, at the head (code index) and at an older commit (git grep).
func TestSearchPathAndOrMatchesGitGrep(t *testing.T) {
	t.Parallel()
	w := gittest.Init(t)
	lines := "foo\nbar\nfoo bar baz\nfoo|bar\nif a || b {\nx := a | b\nabs |x| here\n|x\nc(d)*[e]+ ^f$ g.h\nUPPER Foo BAR\n" +
		"héllo wörld HÉLLO\nabc_foo|2\ngrep 'foo\\|bar'\nbaz only\nqux foo\n\ttab\tbar\na|b\nstraße\n"
	files := []string{"a.go", "a/x.go", "a/sub/y.go", "a-b/z.go", "a0/z.go", "w*.txt", "wab.txt", ":(top).txt", "b/[x]/q.txt", "b/x/q.txt"}
	write := func(msg, content string) {
		for _, p := range files {
			if err := os.MkdirAll(filepath.Join(w, filepath.Dir(p)), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(w, p), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		gittest.Git(t, w, "add", "-A")
		gittest.Git(t, w, "commit", "-q", "-m", msg)
	}
	write("one", "foo old\nbar|x\n"+lines)
	old := gittest.Git(t, w, "rev-parse", "HEAD")
	write("two", lines)
	gittest.Git(t, w, "tag", "v1")
	f := serveParsed(t, w)
	id := gittest.Git(t, w, "rev-parse", "HEAD")
	st, release, err := f.srv.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var repo string
	for k := range st.repos {
		repo = k
	}
	release()
	waitCodeIndex(t, f.srv, repo)

	one := func(words ...string) [][]string {
		var out [][]string
		for _, w := range words {
			out = append(out, []string{w})
		}
		return out
	}
	cases := []struct {
		text  string
		terms [][]string // each a line must hold one of
		read  string
	}{
		{"foo", one("foo"), ""},
		{"FOO Bar", one("foo", "bar"), ""},
		{"foo|bar", [][]string{{"foo", "bar"}}, "foo or bar"},
		{`foo\|bar`, [][]string{{"foo", "bar"}}, "foo or bar"},
		{"foo|bar|baz", [][]string{{"foo", "bar", "baz"}}, "foo or bar or baz"},
		{"foo|baz only", [][]string{{"foo", "baz"}, {"only"}}, "(foo or baz) and only"},
		{"tab|qux foo|bar", [][]string{{"tab", "qux"}, {"foo", "bar"}}, "(tab or qux) and (foo or bar)"},
		{"a || b", one("a", "||", "b"), ""},
		{"a | b", one("a", "|", "b"), ""},
		{"||", one("||"), ""},
		{"|", one("|"), ""},
		{"|x|", one("|x|"), ""},
		{"|x", one("|x"), ""},
		{"c(d)*[e]+", one("c(d)*[e]+"), ""},
		{"^f$|g.h", [][]string{{"^f$|g.h"}}, ""},
		{"g.h|zzz", [][]string{{"g.h", "zzz"}}, "g.h or zzz"},
		{"héllo|qux", [][]string{{"héllo", "qux"}}, "héllo or qux"},
		{"straße", one("straße"), ""},
		{"upper|absent", [][]string{{"upper", "absent"}}, "upper or absent"},
		{"ab|bar", [][]string{{"ab", "bar"}}, "ab or bar"},
		{"--or|-e", [][]string{{"--or|-e"}}, ""},
		{"nothing|nowhere", [][]string{{"nothing", "nowhere"}}, "nothing or nowhere"},
	}
	paths := []string{"", "a", "a/", "a/x.go", "a.go", "a/sub", "w*.txt", ":(top).txt", "b/[x]"}
	for _, commit := range []string{"", old} {
		for _, c := range cases {
			for _, p := range paths {
				args := []string{"-c", "core.quotePath=false", "grep", "-I", "-n", "-i", "-F", "--no-color"}
				for i, alts := range c.terms {
					if i > 0 {
						args = append(args, "--and")
					}
					args = append(args, "(")
					for j, a := range alts {
						if j > 0 {
							args = append(args, "--or")
						}
						args = append(args, "-e", a)
					}
					args = append(args, ")")
				}
				args = append(args, cmp.Or(commit, id), "--")
				if p != "" {
					args = append(args, ":(literal)"+strings.TrimSuffix(p, "/"))
				}
				cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", w}, args...)...) //nolint:gosec // test
				out, err := cmd.Output()
				if exit := new(exec.ExitError); err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
					t.Fatalf("git %q: %v", args, err)
				}
				var want []string
				for l := range strings.Lines(string(out)) {
					// <commit>:<path>:<line>:<text>; the path ".:(top).txt" holds a colon itself.
					_, rest, _ := strings.Cut(l, ":")
					for _, file := range files {
						if after, ok := strings.CutPrefix(rest, file+":"); ok {
							n, _, _ := strings.Cut(after, ":")
							want = append(want, file+":"+n)
						}
					}
				}
				res, err := f.srv.Search(t.Context(), &sourcev1.SearchRequest{Text: c.text, Path: p, Commit: commit, Repo: repo,
					Kinds: []sourcev1.SearchKind{sourcev1.SearchKind_SEARCH_KIND_CODE}, Limit: 100})
				if err != nil {
					t.Fatalf("%q in %q at %q: %v", c.text, p, commit, err)
				}
				var got []string
				var total int64
				for _, g := range res.GetGroups() {
					got, total = hitNames(g), g.GetTotal()
				}
				if len(want) <= 100 {
					slices.Sort(got)
					slices.Sort(want)
					if !slices.Equal(got, want) {
						t.Errorf("%q in %q at %q:\n got  %v\n want %v", c.text, p, commit, got, want)
					}
				} else if total != int64(len(want)) && len(got) != 100 {
					t.Errorf("%q in %q at %q: %d hits of %d, want %d", c.text, p, commit, len(got), total, len(want))
				}
				if res.GetReadAs() != c.read {
					t.Errorf("%q: read as %q, want %q", c.text, res.GetReadAs(), c.read)
				}
			}
		}
		// The files and symbols of a path are those of it and below it, "a0" and "a.go" not.
		res, err := f.srv.Search(t.Context(), &sourcev1.SearchRequest{Text: "go|txt", Path: "a", Commit: commit, Repo: repo, Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range res.GetGroups() {
			switch g.GetKind() {
			case sourcev1.SearchKind_SEARCH_KIND_FILE:
				if got := hitNames(g); !slices.Equal(sorted(got), []string{"a/sub/y.go", "a/x.go"}) {
					t.Errorf("files in a at %q: %v", commit, got)
				}
			case sourcev1.SearchKind_SEARCH_KIND_COMMIT, sourcev1.SearchKind_SEARCH_KIND_PERSON:
				t.Errorf("a path search answered %s", g.GetKind())
			}
		}
	}
	for _, c := range []struct {
		req  *sourcev1.SearchRequest
		code codes.Code
		say  string
	}{
		{&sourcev1.SearchRequest{Text: "foo", Path: "nowhere", Repo: repo}, codes.NotFound, "nowhere"},
		{&sourcev1.SearchRequest{Text: "foo", Path: "nowhere", Repo: repo, Commit: old}, codes.NotFound, "nowhere"},
		{&sourcev1.SearchRequest{Text: "foo", Path: "nowhere"}, codes.NotFound, "nowhere"},
		{&sourcev1.SearchRequest{Text: "foo", Path: ":(glob)**"}, codes.NotFound, "**"},
		{&sourcev1.SearchRequest{Text: "foo", Path: "a/../b", Repo: repo}, codes.InvalidArgument, ".."},
		{&sourcev1.SearchRequest{Text: "foo", Path: "a", Kinds: []sourcev1.SearchKind{sourcev1.SearchKind_SEARCH_KIND_COMMIT}}, codes.InvalidArgument, "path limits"},
		{&sourcev1.SearchRequest{Text: "foo", Path: "a", Kinds: []sourcev1.SearchKind{sourcev1.SearchKind_SEARCH_KIND_PERSON}}, codes.InvalidArgument, "path limits"},
	} {
		_, err := f.srv.Search(t.Context(), c.req)
		if status.Code(err) != c.code || !strings.Contains(status.Convert(err).Message(), c.say) {
			t.Errorf("%v: %v, want %s with %q", c.req, err, c.code, c.say)
		}
	}
}

func sorted(s []string) []string { slices.Sort(s); return s }

// TestSearchWords: which | reads as "or".
func TestSearchWords(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		text  string
		words []string
		read  string
	}{
		{"Foo|Bar", []string{"foo\nbar"}, "foo or bar"},
		{`a\|b c`, []string{"a\nb", "c"}, "(a or b) and c"},
		{"é|_x|9", []string{"é\n_x\n9"}, "é or _x or 9"},
		{"a || b", []string{"a", "||", "b"}, ""},
		{"a||b", []string{"a||b"}, ""},
		{"|x|", []string{"|x|"}, ""},
		{"a|", []string{"a|"}, ""},
		{"f(x)|g", []string{"f(x)|g"}, ""},
		{`a\\|b`, []string{`a\\|b`}, ""},
	} {
		words, read := query.SearchWords(c.text)
		if !slices.Equal(words, c.words) || read != c.read {
			t.Errorf("%q: %q %q, want %q %q", c.text, words, read, c.words, c.read)
		}
	}
}

// The engine's words for a lack of memory name its limits and settings: a caller gets a sentence of ours. It is no
// refusal, since a write may have taken effect before the read that failed (SetSyncSchedule saves, then reads).
func TestLackOfMemory(t *testing.T) {
	t.Parallel()
	engine := errors.New("out of memory error: could not allocate block of size 256.0 KiB (2.7 GiB/2.7 GiB used)")
	err := StatusOf(engine)
	if status.Code(err) != codes.Internal || strings.Contains(err.Error(), "GiB") {
		t.Errorf("a lack of memory is %v, want Internal in our words", err)
	}
	if !lacksMemory(err) || !lacksMemory(errQueryMemory) || !lacksMemory(engine) {
		t.Error("the answer is no longer known as a lack of memory, so no tool asks again with more room")
	}
	// The same words in a query of the caller's own are not the engine's lack.
	if err := StatusOf(&query.QueryError{Kind: "conversion", Message: "Could not convert string 'out of memory' to INT32"}); lacksMemory(err) {
		t.Errorf("a wrong query is %v", err)
	}
}

// A search of every repository names the one it could not read, answers with the others, and keeps nothing: once the
// repository can be read again, the same question finds it.
func TestSearchNamesARepositoryItCouldNotRead(t *testing.T) {
	t.Parallel()
	f := serveParsed(t, searchFixture(t))
	other := gittest.Init(t)
	gittest.Commit(t, other, "über.go", "package other // ü\n", "other: first")
	gittest.Git(t, other, "tag", "v1")
	crawlParsed(t, f.s, other)
	ctx := t.Context()
	if err := f.srv.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	st, release, err := f.srv.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	// git grep answers for a word outside ASCII, from the repository's own folder.
	search := func() *sourcev1.SearchGroup {
		t.Helper()
		r, err := f.srv.Search(ctx, &sourcev1.SearchRequest{Text: "ü", Kinds: []sourcev1.SearchKind{sourcev1.SearchKind_SEARCH_KIND_CODE}})
		if err != nil {
			t.Fatal(err)
		}
		return r.GetGroups()[0]
	}
	var lost *query.Repo
	for _, r := range st.repos {
		if strings.Contains(r.Row.DisplayName, filepath.Base(other)) {
			lost = r
		}
	}
	if lost == nil {
		t.Fatal("the second repository is not there")
	}
	dir, err := st.engine.MirrorDir(lost.Row.RepoID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, dir+".away"); err != nil {
		t.Fatal(err)
	}
	g := search()
	if !g.GetPartial() || len(g.GetPartialRepos()) != 1 || g.GetPartialRepos()[0] != st.nameOf(lost.Row) || g.GetTotal() == 0 {
		t.Errorf("without its folder: partial %v %q, %d hits", g.GetPartial(), g.GetPartialRepos(), g.GetTotal())
	}
	n := g.GetTotal()
	if err := os.Rename(dir+".away", dir); err != nil {
		t.Fatal(err)
	}
	if g := search(); g.GetPartial() || g.GetTotal() <= n {
		t.Errorf("with its folder again: partial %v, %d hits, %d before", g.GetPartial(), g.GetTotal(), n)
	}
}

// Without its index a search reads the lake as every other heavy query does: in a turn.
func TestSearchWithoutAnIndexTakesATurn(t *testing.T) {
	t.Parallel()
	f := serveParsed(t, searchFixture(t))
	f.srv.warming.Store(false)
	for _, kind := range []sourcev1.SearchKind{sourcev1.SearchKind_SEARCH_KIND_SYMBOL, sourcev1.SearchKind_SEARCH_KIND_PERSON} {
		r := func() *query.Repo {
			st, release, err := f.srv.acquire(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			for _, r := range st.repos {
				return r
			}
			return nil
		}()
		if err := f.srv.turns.sem.Acquire(t.Context(), f.srv.turns.n); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			var err error
			if kind == sourcev1.SearchKind_SEARCH_KIND_SYMBOL {
				_, _, err = searchOf(t.Context(), f.srv, nil, nil, func() ([]query.SymbolHit, int64, error) { return nil, 0, nil })
			} else {
				var head git.OID
				if head, err = r.Head(t.Context(), "commit"); err == nil {
					_, _, err = f.srv.searchPeople(t.Context(), r, nil, head, []string{"a"}, 5)
				}
			}
			done <- err
		}()
		select {
		case err := <-done:
			t.Errorf("%v: it did not wait for a turn (%v)", kind, err)
			done <- err
		case <-time.After(150 * time.Millisecond):
		}
		f.srv.turns.sem.Release(f.srv.turns.n)
		if err := <-done; err != nil {
			t.Errorf("%v: %v", kind, err)
		}
	}
}

// While a repository cannot be read, nobody is given another one as the only one that defines a name, and nothing is
// kept: once all can be read the question finds it.
func TestHoldersOfNameWithAnUnreadRepository(t *testing.T) {
	t.Parallel()
	f := serveParsed(t, searchFixture(t))
	f.srv.warming.Store(false) // no index: the names are read from the lake
	ctx := t.Context()
	have := map[string]bool{}
	ids := func() (added string) {
		t.Helper()
		st, release, err := f.srv.acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		for id := range st.repos {
			if !have[id] {
				have[id], added = true, id
			}
		}
		return added
	}
	ids()
	add := func(file, text string) string {
		t.Helper()
		w := gittest.Init(t)
		gittest.Commit(t, w, file, text, "first")
		gittest.Git(t, w, "tag", "v1")
		crawlParsed(t, f.s, w)
		if err := f.srv.refresh(ctx); err != nil {
			t.Fatal(err)
		}
		return ids()
	}
	inA := add("a.go", "package a\n\nfunc OnlyInA() {}\n\nfunc InBoth() {}\n")
	old, release, err := f.srv.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	gone := old.repos[inA] // its engine closes with the state, so nothing of it can be read then
	release()
	inB := add("b.go", "package b\n\nfunc InBoth() {}\n")
	for i := 0; ; i++ {
		if err := gone.Each(ctx, "SELECT count(*) FROM symbols", nil, func([]any) error { return nil }); err != nil {
			break
		}
		if i == 500 {
			t.Fatal("the old state can still be read")
		}
		time.Sleep(10 * time.Millisecond)
	}
	st, release, err := f.srv.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	short := &state{lakeID: st.lakeID, snaps: st.snaps, engine: st.engine, catalog: st.catalog, live: st.live, repos: maps.Clone(st.repos)}
	short.repos[inA] = gone
	ask := func(st *state, name string) ([]string, error) { return f.srv.holdersOfName(ctx, st, name, "", false) }

	found, err := ask(short, "OnlyInA")
	if _, told := oneHolder(short, "", found, err, "OnlyInA is in"); !isStillReading(told) {
		t.Errorf("a name only the unread repository defines: %v, %v", found, told)
	}
	name := short.repos[inB].Row.DisplayName
	if ids, err := ask(short, "InBoth"); !isStillReading(err) || !strings.Contains(err.Error(), "only "+name+" defines") {
		t.Errorf("a name another repository defines too: %v, %v, want to be told of %s", ids, err, name)
	}
	if ids, err := ask(st, "OnlyInA"); err != nil || !slices.Equal(ids, []string{inA}) {
		t.Errorf("when all can be read: %v, %v, want %s", ids, err, inA)
	}
	want := []string{inA, inB}
	slices.Sort(want)
	if ids, err := ask(st, "InBoth"); err != nil || !slices.Equal(ids, want) {
		t.Errorf("when all can be read: %v, %v, want %v", ids, err, want)
	}
	// Then it is kept, and a name that is nowhere is an answer, not an error.
	if ids, err := ask(short, "InBoth"); err != nil || !slices.Equal(ids, want) {
		t.Errorf("the kept answer: %v, %v, want %v", ids, err, want)
	}
	if ids, err := ask(st, "Nowhere"); err != nil || len(ids) != 0 {
		t.Errorf("a name that is nowhere: %v, %v", ids, err)
	}
}

// A repository whose one crawled tip is a tag on a tree has no commit, for good: a search of all is whole without it, and
// a name or a path is found in the others.
func TestSearchBesideARepositoryWithoutACommit(t *testing.T) {
	t.Parallel()
	w := gittest.Init(t)
	gittest.Commit(t, w, "a.go", "package a\n\nfunc OnlyHere() {}\n", "first")
	gittest.Git(t, w, "tag", "v1")
	f := serveParsed(t, w)
	f.srv.warming.Store(false)
	other := gittest.Init(t)
	gittest.Commit(t, other, "b.go", "package b\n", "first")
	gittest.Git(t, other, "tag", "tree", "HEAD^{tree}")
	l := laketest.OpenWrite(t, f.s)
	in, err := crawl.ResolveInputs(f.s, []string{other})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{Selection: crawl.Selection{Tags: []string{"tree"}, Baseline: "none"}}); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := f.srv.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	st, release, err := f.srv.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	bare := 0
	for _, r := range st.repos {
		if _, err := r.Head(ctx, "commit"); errors.Is(err, query.ErrInvalid) {
			bare++
		}
	}
	if len(st.repos) != 2 || bare != 1 {
		t.Fatalf("%d repositories, %d with a tree as their only tip", len(st.repos), bare)
	}
	r, err := f.srv.Search(ctx, &sourcev1.SearchRequest{Text: "OnlyHere", Kinds: []sourcev1.SearchKind{sourcev1.SearchKind_SEARCH_KIND_SYMBOL}})
	if err != nil {
		t.Fatal(err)
	}
	if g := r.GetGroups()[0]; g.GetPartial() || g.GetTotal() != 1 {
		t.Errorf("a search of all: partial %v %q, %d hits", g.GetPartial(), g.GetPartialRepos(), g.GetTotal())
	}
	if ids, err := f.srv.holdersOfName(ctx, st, "OnlyHere", "", false); err != nil || len(ids) != 1 {
		t.Errorf("the holders of a name: %v, %v", ids, err)
	}
	if ids, err := f.srv.holdersOfPath(ctx, st, "a.go"); err != nil || len(ids) != 1 {
		t.Errorf("the holders of a path: %v, %v", ids, err)
	}
}

package source

import (
	"bytes"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/rs/zerolog"
	"google.golang.org/protobuf/types/known/durationpb"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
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

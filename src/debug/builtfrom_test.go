package debug

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/protocol"
	"google.golang.org/grpc/metadata"
)

var openRev, listedRev, bothRev, goneRev = strings.Repeat("a1", 20), strings.Repeat("b2", 20), strings.Repeat("d4", 20), strings.Repeat("c3", 20)

// twoRepos is a lake with an open repository and a listed one. Both have the tag v1.0.0, the branch
// main and the commit bothRev.
type twoRepos struct{ err error }

func (twoRepos) ListRepositories(context.Context, *sourcev1.ListRepositoriesRequest) (*sourcev1.ListRepositoriesResponse, error) {
	return &sourcev1.ListRepositoriesResponse{Repositories: []*sourcev1.Repository{{Id: "open", Name: "acme/site"}, {Id: "listed", Name: "acme/app"}}}, nil
}

func (twoRepos) Resolve(_ context.Context, r *sourcev1.ResolveRequest) (*sourcev1.ResolveResponse, error) {
	own := map[string]string{"open": openRev, "listed": listedRev}[r.GetRepo()]
	if slices.Contains([]string{"v1.0.0", "main", own}, r.GetRev()) {
		return &sourcev1.ResolveResponse{Repo: r.GetRepo(), Commit: own}, nil
	}
	return nil, errors.New("no such revision")
}

func (twoRepos) FindFiles(context.Context, *sourcev1.FindFilesRequest) (*sourcev1.FindFilesResponse, error) {
	return &sourcev1.FindFilesResponse{}, nil
}

func (l twoRepos) CommitHolders(_ context.Context, commits []string) (map[string][]string, error) {
	out := map[string][]string{}
	for _, r := range []struct{ rev, id string }{{bothRev, "listed"}, {listedRev, "listed"}, {bothRev, "open"}, {openRev, "open"}} {
		for _, c := range commits {
			if strings.HasPrefix(r.rev, c) {
				out[c] = append(out[c], r.id)
			}
		}
	}
	return out, l.err
}

// filtered is the context of a call whose answer the gateway filters.
func filtered(t testing.TB) context.Context {
	return metadata.NewIncomingContext(t.Context(), metadata.Pairs(protocol.MDFiltered, "1"))
}

// sendLog sends one log record as a service of that version and vcs.revision ("" for none).
func sendLog(t *testing.T, url, service, version, rev, body string) {
	t.Helper()
	attrs := fmt.Sprintf(`{"key":"service.name","value":{"stringValue":%q}}`, service)
	for k, v := range map[string]string{"service.version": version, "vcs.revision": rev} {
		if v != "" {
			attrs += fmt.Sprintf(`,{"key":%q,"value":{"stringValue":%q}}`, k, v)
		}
	}
	req := fmt.Sprintf(`{"resourceLogs":[{"resource":{"attributes":[%s]},"scopeLogs":[{"logRecords":[{"timeUnixNano":"1764493200000000000","severityNumber":17,"body":{"stringValue":%q}}]}]}]}`, attrs, body)
	if code, b := post(t, url+"/v1/logs", "application/json", []byte(req), false); code != http.StatusOK {
		t.Fatalf("logs: %d %s", code, b)
	}
}

// A record says which repositories it can be from by the commits its service and version sent, and
// says nothing when one of them could be from anywhere. A name that more than one repository can
// have, a tag or a branch, proves nothing.
func TestBuiltFrom(t *testing.T) {
	type sent struct{ version, rev string }
	for _, c := range []struct {
		name string
		sent []sent
		want string
	}{
		{"the commit", []sent{{"", openRev}}, "open"},
		{"the commit, with a tag", []sent{{"v1.0.0", openRev}}, "open"},
		{"a Go pseudo-version", []sent{{"v0.0.0-20261130093000-" + openRev[:12], ""}}, "open"},
		{"a listed commit", []sent{{"", listedRev}}, "listed"},
		{"a commit both have", []sent{{"v1.0.0", bothRev}}, "listed open"},
		{"a tag", []sent{{"v1.0.0", ""}}, ""},
		{"a branch", []sent{{"main", ""}}, ""},
		{"a branch as the revision", []sent{{"v1.0.0", "main"}}, ""},
		{"too few digits", []sent{{openRev[:8], ""}}, ""},
		{"a commit in no repository, with a tag", []sent{{"v1.0.0", goneRev}}, ""},
		{"two builds of one version", []sent{{"dev", openRev}, {"dev", listedRev}}, "listed open"},
		{"two builds of one version, one of an unknown commit", []sent{{"dev", openRev}, {"dev", goneRev}}, ""},
		{"two builds of one version, one with no commit", []sent{{"dev", openRev}, {"dev", ""}}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := openStore(t)
			hs := httptest.NewServer(st.Handler())
			t.Cleanup(hs.Close)
			for _, r := range c.sent {
				sendLog(t, hs.URL, "api", r.version, r.rev, "hello")
			}
			version := cmp.Or(c.sent[0].version, c.sent[0].rev)
			if got := strings.Join(NewServer(st, nil, twoRepos{}).coder(st).from(filtered(t), "api", version), " "); got != c.want {
				t.Errorf("built from %q, want %q", got, c.want)
			}
			// A lake that cannot say names none, and a call that is not filtered has none.
			if got := NewServer(st, nil, twoRepos{errors.New("busy")}).coder(st).from(filtered(t), "api", version); len(got) != 0 {
				t.Errorf("with no answer of the lake: %q", got)
			}
			if got := NewServer(st, nil, twoRepos{}).coder(st).from(t.Context(), "api", version); len(got) != 0 {
				t.Errorf("not filtered: %q", got)
			}
		})
	}
}

// What a store holds from before it kept commits is from an unknown build, also when a build of
// the same service and version names its commit now, until the retention has dropped it.
func TestBuiltFromBeforeCommitsWereKept(t *testing.T) {
	st := openStore(t)
	hs := httptest.NewServer(st.Handler())
	t.Cleanup(hs.Close)
	sendLog(t, hs.URL, "api", "dev", openRev, "old")
	// As migration 00028 leaves such a build.
	if _, err := st.db.ExecContext(t.Context(), `UPDATE debug_build_commits SET commit_id = ''`); err != nil {
		t.Fatal(err)
	}
	from := func() []string { return NewServer(st, nil, twoRepos{}).coder(st).from(filtered(t), "api", "dev") }

	st.now = func() time.Time { return time.Now().Add(2 * time.Minute) }
	sendLog(t, hs.URL, "api", "dev", openRev, "new")
	if got := from(); len(got) != 0 {
		t.Errorf("built from %q while an old record is kept", got)
	}
	st.now = func() time.Time {
		return time.Now().Add(time.Duration(st.days)*24*time.Hour + time.Minute + 30*time.Second)
	}
	if _, err := st.Prune(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := from(); len(got) != 0 {
		t.Errorf("built from %q: a commit is dropped before the last record it can have sent", got)
	}
	sendLog(t, hs.URL, "api", "dev", openRev, "newer")
	st.now = func() time.Time { return time.Now().Add(time.Duration(st.days)*24*time.Hour + 4*time.Minute) }
	if _, err := st.Prune(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := from(); !slices.Equal(got, []string{"open"}) {
		t.Errorf("built from %q after the retention, want open", got)
	}
}

// A caller whose answers the gateway filters pages and searches over the records it may read: a
// query that only a withheld record matches answers as one that nothing matches, and no page is
// empty or short because of one.
func TestFilteredCallerPages(t *testing.T) {
	st := openStore(t)
	hs := httptest.NewServer(st.Handler())
	t.Cleanup(hs.Close)
	s := NewServer(st, nil, twoRepos{})
	span := `{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":%q}},{"key":"vcs.revision","value":{"stringValue":%q}}]},` +
		`"scopeSpans":[{"spans":[{"traceId":"%032x","spanId":"%016x","parentSpanId":%q,"name":%q,"startTimeUnixNano":"1764493200000000000","endTimeUnixNano":"1764493200100000000"%s}]}]}`
	send := func(spans ...string) {
		t.Helper()
		if code, got := post(t, hs.URL+"/v1/traces", "application/json", []byte(`{"resourceSpans":[`+strings.Join(spans, ",")+`]}`), false); code != http.StatusOK {
			t.Fatalf("traces: %d %s", code, got)
		}
	}
	const boom = `,"status":{"code":2,"message":"boom"}`
	revs := map[string]string{"open": openRev, "listed": listedRev}
	for i := range 6 {
		svc := []string{"open", "listed"}[i%2]
		sendLog(t, hs.URL, svc, "", revs[svc], "word of "+svc)
		send(fmt.Sprintf(span, svc, revs[svc], i+1, i+1, "", "GET /"+svc, ""))
		if _, err := st.addCrash(t.Context(), build{Service: svc, Version: revs[svc], Commit: revs[svc]}, "report", "", "panic: x", crash{Panic: fmt.Sprint("x", i)}); err != nil {
			t.Fatal(err)
		}
	}
	// An open root with the error of a listed build is withheld too.
	send(fmt.Sprintf(span, "open", openRev, 99, 98, "", "GET /mixed", ""), fmt.Sprintf(span, "listed", listedRev, 99, 99, fmt.Sprintf("%016x", 98), "child", boom))

	lists := map[string]func(ctx context.Context, query, token string) (n int, next string, err error){
		"logs": func(ctx context.Context, q, token string) (int, string, error) {
			r, err := s.ListLogs(ctx, &debugv1.ListLogsRequest{Query: q, PageSize: 1, PageToken: token})
			return len(r.GetLogs()), r.GetNextPageToken(), err
		},
		"traces": func(ctx context.Context, q, token string) (int, string, error) {
			r, err := s.FindTraces(ctx, &debugv1.FindTracesRequest{Query: q, PageSize: 1, PageToken: token})
			return len(r.GetTraces()), r.GetNextPageToken(), err
		},
		"crashes": func(ctx context.Context, q, token string) (int, string, error) {
			r, err := s.ListCrashes(ctx, &debugv1.ListCrashesRequest{Service: q, PageSize: 1, PageToken: token})
			return len(r.GetCrashes()), r.GetNextPageToken(), err
		},
	}
	pages := func(name string, ctx context.Context, q string) int {
		t.Helper()
		for i, token := 0, ""; ; i++ {
			n, next, err := lists[name](ctx, q, token)
			if err != nil || n == 0 && next != "" || i > 20 {
				t.Fatalf("%s %q, page %d: %d rows, next %q, %v", name, q, i, n, next, err)
			}
			if token = next; next == "" {
				return i + n
			}
		}
	}
	for _, c := range []struct {
		name, query       string
		all, before, open int // for a caller with no filter, before the judge is set, and with it
	}{
		{"logs", "", 6, 0, 3},
		{"logs", "word of listed", 3, 0, 0},
		{"logs", "nothing", 0, 0, 0},
		{"traces", "", 7, 0, 3},
		{"traces", "GET /listed", 3, 0, 0},
		{"traces", "mixed", 1, 0, 0},
		{"crashes", "", 6, 0, 3},
		{"crashes", "listed", 3, 0, 0},
	} {
		s.open.Store(nil)
		before := pages(c.name, filtered(t), c.query)
		s.SetOpenRepository(func(id string) bool { return id == "open" })
		if all, open := pages(c.name, t.Context(), c.query), pages(c.name, filtered(t), c.query); all != c.all || before != c.before || open != c.open {
			t.Errorf("%s %q: %d, %d before the judge is set, %d filtered; want %d, %d, %d", c.name, c.query, all, before, open, c.all, c.before, c.open)
		}
	}
	tg, err := s.ListTargets(filtered(t), &debugv1.ListTargetsRequest{})
	if err != nil || len(tg.GetTargets()) != 1 || tg.GetTargets()[0].GetService() != "open" || tg.GetTargets()[0].GetLogs() != 3 {
		t.Errorf("targets %v, %v", tg, err)
	}
}

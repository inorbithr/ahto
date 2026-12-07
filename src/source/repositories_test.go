package source

import (
	"errors"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/adapters/duckdb/duckdbtest"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/internal/paging"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/syncer"
)

// The Repositories board: a query on the name, the orders, the pages, the state counts and
// the stats of each row, with public mode hiding emails in names.
func TestListRepositoriesBoard(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	repo := func(name string) string {
		dir := filepath.Join(root, name)
		gittest.Git(t, "", "init", "-q", "-b", "main", dir)
		return dir
	}
	// alpha-svc: three changes by two people, one of them a year before the others.
	alpha := repo("alpha-svc")
	gittest.Commit(t, alpha, "a.go", "package a\n", "one")
	gittest.Commit(t, alpha, "b.go", "package a\n", "two")
	gittest.Git(t, alpha, "commit", "-q", "--allow-empty", "-m", "three", "--author=Ann Lee <ann@example.com>", "--date=2025-01-15T10:00:00Z")
	gittest.Git(t, alpha, "tag", "v1")
	// beta-web: one change with a big file.
	beta := repo("beta-web")
	gittest.Commit(t, beta, "big.txt", strings.Repeat("x", 4096), "big")
	gittest.Git(t, beta, "tag", "v1")

	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, alpha, false)
	crawlInto(t, s, beta, true)
	f := serveSettings(t, alpha, s)
	ctx := t.Context()
	list := func(req *sourcev1.ListRepositoriesRequest) *sourcev1.ListRepositoriesResponse {
		t.Helper()
		out, err := f.srv.ListRepositories(ctx, req)
		if err != nil {
			t.Fatalf("ListRepositories(%v): %v", req, err)
		}
		return out
	}
	names := func(out *sourcev1.ListRepositoriesResponse) (n []string) {
		for _, r := range out.GetRepositories() {
			n = append(n, filepath.Base(r.GetName()))
		}
		return n
	}

	all := list(&sourcev1.ListRepositoriesRequest{})
	if got := names(all); strings.Join(got, ",") != "alpha-svc,beta-web" || all.GetTotalSize() != 2 || all.GetOkCount() != 2 ||
		all.GetNeedsAttentionCount() != 0 || all.GetNextPageToken() != "" || all.GetRepositories()[0].GetStats() != nil {
		t.Fatalf("empty request: %v (%v)", got, all)
	}
	if got := names(list(&sourcev1.ListRepositoriesRequest{Query: "WEB  beta"})); strings.Join(got, ",") != "beta-web" {
		t.Errorf("query \"WEB  beta\": %v, want beta-web", got)
	}
	if out := list(&sourcev1.ListRepositoriesRequest{Query: "alpha web"}); len(out.GetRepositories()) != 0 || out.GetOkCount() != 0 {
		t.Errorf("query \"alpha web\": %v, want none", out)
	}
	if out := list(&sourcev1.ListRepositoriesRequest{State: "needs_attention"}); len(out.GetRepositories()) != 0 || out.GetOkCount() != 2 {
		t.Errorf("state needs_attention: %v, want no rows and ok_count 2", out)
	}

	// Pages of one, by size: beta-web is bigger.
	p1 := list(&sourcev1.ListRepositoriesRequest{OrderBy: "size", PageSize: 1, Stats: true})
	if got := names(p1); strings.Join(got, ",") != "beta-web" || p1.GetNextPageToken() == "" || p1.GetTotalSize() != 2 {
		t.Fatalf("size page 1: %v (%v)", got, p1)
	}
	p2 := list(&sourcev1.ListRepositoriesRequest{OrderBy: "size", PageSize: 1, PageToken: p1.GetNextPageToken(), Stats: true})
	if got := names(p2); strings.Join(got, ",") != "alpha-svc" || p2.GetNextPageToken() != "" {
		t.Fatalf("size page 2: %v (%v)", got, p2)
	}
	// A token pages the request that made it (issue 994): the same request keeps paging with
	// another page_size, another sort or filter is refused.
	for name, req := range map[string]*sourcev1.ListRepositoriesRequest{
		"another page_size": {OrderBy: "size", PageSize: 5, PageToken: p1.GetNextPageToken(), Stats: true},
	} {
		if out, err := f.srv.ListRepositories(ctx, req); err != nil || strings.Join(names(out), ",") != "alpha-svc" {
			t.Errorf("%s: %v, %v; want alpha-svc", name, names(out), err)
		}
	}
	for name, req := range map[string]*sourcev1.ListRepositoriesRequest{
		"another sort":   {OrderBy: "name", PageSize: 1, PageToken: p1.GetNextPageToken(), Stats: true},
		"another filter": {OrderBy: "size", Query: "alpha", PageSize: 1, PageToken: p1.GetNextPageToken(), Stats: true},
	} {
		if _, err := f.srv.ListRepositories(ctx, req); !errors.Is(err, paging.ErrToken) {
			t.Errorf("%s: %v, want paging.ErrToken", name, err)
		}
	}
	if got := names(list(&sourcev1.ListRepositoriesRequest{OrderBy: "changes"})); strings.Join(got, ",") != "alpha-svc,beta-web" {
		t.Errorf("order changes: %v", got)
	}

	st := p2.GetRepositories()[0].GetStats()
	head := gittest.Git(t, alpha, "rev-parse", "HEAD")
	now := time.Now().UTC()
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, 1-statsMonths, 0)
	var sum int64
	for _, n := range st.GetMonthlyCommits() {
		sum += n
	}
	if st.GetHeadCommit() != head || len(st.GetMonthlyCommits()) != statsMonths || st.GetFirstMonth() != first.Format("2006-01") ||
		sum != 3 || st.GetChanges() != 3 || st.GetPeople() != 2 || strings.Join(st.GetTopPeople(), ",") != "ahto test,Ann Lee" ||
		st.GetFiles() != 2 || st.GetBytes() != 20 || st.GetLastChangeAuthor() != "Ann Lee" ||
		!st.GetLastChangeTime().AsTime().Equal(time.Date(2025, 1, 15, 10, 0, 0, 0, time.UTC)) || st.GetLastError() != "" {
		t.Errorf("alpha-svc stats: %v", st)
	}

	// Totals cover every repository that matches, not only the page; people once per name.
	tot := list(&sourcev1.ListRepositoriesRequest{PageSize: 1, Totals: true}).GetTotals()
	if tot.GetRepositories() != 2 || tot.GetChanges() != 4 || tot.GetPeople() != 2 || tot.GetFiles() != 3 || tot.GetBytes() != 4116 ||
		!tot.GetFirstChangeTime().AsTime().Equal(time.Date(2025, 1, 15, 10, 0, 0, 0, time.UTC)) ||
		!tot.GetLastChangeTime().AsTime().After(tot.GetFirstChangeTime().AsTime()) {
		t.Errorf("totals: %v", tot)
	}
	if tot := list(&sourcev1.ListRepositoriesRequest{Query: "beta", Totals: true}).GetTotals(); tot.GetRepositories() != 1 ||
		tot.GetChanges() != 1 || tot.GetPeople() != 1 || tot.GetBytes() != 4096 {
		t.Errorf("totals for beta: %v", tot)
	}
	if all.GetTotals() != nil {
		t.Errorf("totals without asking: %v", all.GetTotals())
	}

	for _, bad := range []*sourcev1.ListRepositoriesRequest{
		{OrderBy: "stars"}, {State: "broken"}, {PageSize: -1}, {PageToken: "x"}, {PageToken: "3"},
	} {
		if _, err := f.srv.ListRepositories(ctx, bad); status.Code(err) != codes.InvalidArgument {
			t.Errorf("ListRepositories(%v): %v, want InvalidArgument", bad, err)
		}
	}
	// An oversized page is the largest one (AIP-158), not an error.
	if _, err := f.srv.ListRepositories(ctx, &sourcev1.ListRepositoriesRequest{PageSize: maxLimit + 1}); err != nil {
		t.Errorf("ListRepositories(page_size %d): %v", maxLimit+1, err)
	}
}

// repo_summary answers a row for each repository ListRepositories lists and no other: a
// removed repository leaves both, and a call that names it is refused as NotFound. The
// head's subject has its emails masked.
func TestRepoSummary(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	repo := func(name string) string {
		dir := filepath.Join(root, name)
		gittest.Git(t, "", "init", "-q", "-b", "main", dir)
		return dir
	}
	alpha := repo("alpha-svc")
	gittest.Git(t, alpha, "commit", "-q", "--allow-empty", "-m", "one", "--author=Ann Lee <ann@example.com>", "--date=2025-01-15T10:00:00Z")
	gittest.Git(t, alpha, "commit", "-q", "--allow-empty", "-m", "fix from bo@example.org\n\nbody", "--author=Bo <bo@example.org>", "--date=2025-03-01T08:00:00Z")
	gittest.Git(t, alpha, "tag", "v1")
	beta := repo("beta-web")
	gittest.Commit(t, beta, "big.txt", "x\n", "big")
	gittest.Git(t, beta, "tag", "v1")

	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, alpha, false)
	crawlInto(t, s, beta, true)
	f := serveSettings(t, alpha, s)
	ctx := t.Context()
	summary := func(repository string) ([]map[string]string, error) {
		t.Helper()
		return callBuiltin(t, f.srv.Builtins(), repository, "repo_summary", nil)
	}
	listed, err := f.srv.ListRepositories(ctx, &sourcev1.ListRepositoriesRequest{})
	if err != nil || len(listed.GetRepositories()) != 2 {
		t.Fatalf("ListRepositories: %v %v", listed, err)
	}
	alphaRow, betaRow := listed.GetRepositories()[0], listed.GetRepositories()[1]
	head := strings.TrimSpace(gittest.Git(t, alpha, "rev-parse", "HEAD"))

	rows, err := summary("")
	if err != nil || len(rows) != 2 {
		t.Fatalf("repo_summary: %v %v", rows, err)
	}
	want := map[string]string{"repo": alphaRow.GetName(), "commits": "2", "authors": "2", "first_time": "1736935200", "last_time": "1740816000",
		"last_commit": head, "last_subject": "fix from " + query.HiddenEmail}
	if !has(rows, want) || rows[1]["repo"] != betaRow.GetName() || rows[1]["commits"] != "1" {
		t.Fatalf("repo_summary = %v, want first %v", rows, want)
	}
	if rows, err := summary(alphaRow.GetId()); err != nil || len(rows) != 1 || !has(rows, want) {
		t.Fatalf("repo_summary of alpha: %v %v", rows, err)
	}
	if rows, err := callBuiltin(t, f.srv.Builtins(), "", "repo_summary", map[string]string{"limit": "1"}); err != nil || len(rows) != 1 {
		t.Fatalf("repo_summary limit 1: %v %v", rows, err)
	}

	// Through the function service, as function_call reaches it: the service resolves the
	// named repository to its head, which must not read as a commit the caller sent
	// (issue 341). A commit the caller does send is still refused.
	fns, err := function.NewServer(function.ServerOptions{Dir: t.TempDir(), Resolve: f.srv.FunctionResolve(), Builtins: f.srv.Builtins(), Logger: zerolog.Nop()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fns.Close(ctx) })
	one, err := fns.Call(ctx, &functionv1.CallRequest{Name: "repo_summary", Repository: alphaRow.GetId()})
	if err != nil || one.GetRows().GetRows() != 1 || one.GetRows().GetColumns()[0].GetStrings()[0] != alphaRow.GetName() {
		t.Fatalf("Call repo_summary with repository: %v %v", one, err)
	}
	both, err := fns.Call(ctx, &functionv1.CallRequest{Name: "repo_summary", Repositories: []string{alphaRow.GetId(), betaRow.GetId()}})
	if err != nil || both.GetRows().GetRows() != 2 || both.GetRows().GetColumns()[0].GetName() != "repository" {
		t.Fatalf("Call repo_summary with repositories: %v %v", both, err)
	}
	all, err := fns.Call(ctx, &functionv1.CallRequest{Name: "repo_summary"})
	if err != nil || all.GetRows().GetRows() != 2 {
		t.Fatalf("Call repo_summary with neither: %v %v", all, err)
	}
	for _, name := range []string{"repo_summary", "shared_authors"} {
		if _, err := fns.Call(ctx, &functionv1.CallRequest{Name: name, Repository: alphaRow.GetId(), CommitOid: head}); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "takes no commit") {
			t.Errorf("Call %s with a commit: %v, want InvalidArgument takes no commit", name, err)
		}
		if name == "shared_authors" && !duckdb.ArrowBuilt {
			continue // it answers over Arrow
		}
		if _, err := fns.Call(ctx, &functionv1.CallRequest{Name: name, Repository: alphaRow.GetId()}); err != nil {
			t.Errorf("Call %s with repository: %v", name, err)
		}
	}

	if _, err := f.srv.RemoveRepository(ctx, &sourcev1.RemoveRepositoryRequest{Repo: betaRow.GetId()}); err != nil {
		t.Fatal(err)
	}
	if rows, err := summary(""); err != nil || len(rows) != 1 || rows[0]["repo"] != alphaRow.GetName() {
		t.Fatalf("repo_summary after removing beta: %v %v", rows, err)
	}
	for _, name := range []string{betaRow.GetId(), betaRow.GetName(), "nothing"} {
		if _, err := summary(name); status.Code(err) != codes.NotFound {
			t.Errorf("repo_summary of %s: %v, want NotFound", name, err)
		}
	}
}

// shared_authors answers the people who committed to two or more listed repositories,
// once each however many emails case or name they used, masked, and only the people of
// the repository a call names.
func TestSharedAuthors(t *testing.T) {
	t.Parallel()
	duckdbtest.NeedArrow(t)
	root := t.TempDir()
	repo := func(name string) string {
		dir := filepath.Join(root, name)
		gittest.Git(t, "", "init", "-q", "-b", "main", dir)
		return dir
	}
	alpha, beta, gamma := repo("alpha-svc"), repo("beta-web"), repo("gamma-lib")
	commit := func(dir, author, date string) {
		gittest.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "c "+date, "--author="+author, "--date="+date)
	}
	commit(alpha, "Ann Lee <ann@example.com>", "2025-01-15T10:00:00Z")
	// Bo's git name is an email address, so the author column must hide it.
	commit(alpha, "bo@example.org <bo@example.org>", "2025-01-16T10:00:00Z")
	commit(beta, "Ann L <ann@example.com>", "2025-02-01T10:00:00Z")
	commit(gamma, "Ann Lee <ann@example.com>", "2025-03-01T10:00:00Z")
	commit(gamma, "bo@example.org <bo@example.org>", "2025-03-02T10:00:00Z")
	commit(gamma, "Cy <cy@example.net>", "2025-03-03T10:00:00Z")
	// Dee and Eve commit with no email, each to one repository: two people, not one shared.
	commit(alpha, "Dee <>", "2025-01-17T10:00:00Z")
	commit(beta, "Eve <>", "2025-02-02T10:00:00Z")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	for i, dir := range []string{alpha, beta, gamma} {
		gittest.Git(t, dir, "tag", "v1")
		crawlInto(t, s, dir, i == 2)
	}
	f := serveSettings(t, alpha, s)
	listed, err := f.srv.ListRepositories(t.Context(), &sourcev1.ListRepositoriesRequest{})
	if err != nil || len(listed.GetRepositories()) != 3 {
		t.Fatalf("ListRepositories: %v %v", listed, err)
	}
	name := map[string]string{}
	for _, r := range listed.GetRepositories() {
		name[filepath.Base(r.GetName())] = r.GetName()
	}
	shared := func(repository string, args map[string]string) []map[string]string {
		t.Helper()
		rows, err := callBuiltin(t, f.srv.Builtins(), repository, "shared_authors", args)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	rows := shared("", nil)
	ann := map[string]string{"author": "Ann Lee", "repo_count": "3", "commits": "3", "last_time": "1740823200"}
	if len(rows) != 2 || !has(rows[:1], ann) || rows[1]["author"] != query.HiddenEmail || rows[1]["repo_count"] != "2" {
		t.Fatalf("shared_authors = %v, want Ann in 3 then Bo in 2, no Cy", rows)
	}
	if rows := shared("", map[string]string{"limit": "1"}); len(rows) != 1 {
		t.Errorf("shared_authors limit 1 = %v", rows)
	}
	for _, r := range shared("", nil) {
		if strings.Contains(r["repos"], "@") || strings.Contains(r["author"], "@") {
			t.Errorf("shared_authors shows an email: %v", r)
		}
	}
	if rows := shared(name["beta-web"], nil); len(rows) != 1 || rows[0]["author"] != "Ann Lee" {
		t.Errorf("shared_authors of beta = %v, want Ann only", rows)
	}
	if _, err := callBuiltin(t, f.srv.Builtins(), "nothing", "shared_authors", nil); status.Code(err) != codes.NotFound {
		t.Errorf("shared_authors of an unknown repository: %v, want NotFound", err)
	}
}

// ResolveRepo is what the gateway's scoped-role check resolves a repository with: a live
// repository resolves by name and by id, a removed one by neither.
func TestResolveRepoRefusesRemoved(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	repo := func(name string) string {
		dir := filepath.Join(root, name)
		gittest.Git(t, "", "init", "-q", "-b", "main", dir)
		gittest.Commit(t, dir, "a.txt", "x\n", "one")
		gittest.Git(t, dir, "tag", "v1")
		return dir
	}
	alpha, beta := repo("alpha-svc"), repo("beta-web")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, alpha, false)
	crawlInto(t, s, beta, false)
	f := serveSettings(t, alpha, s)
	listed, err := f.srv.ListRepositories(t.Context(), &sourcev1.ListRepositoriesRequest{})
	if err != nil || len(listed.GetRepositories()) != 2 {
		t.Fatalf("ListRepositories: %v %v", listed, err)
	}
	alphaRow, betaRow := listed.GetRepositories()[0], listed.GetRepositories()[1]
	for _, name := range []string{alphaRow.GetName(), alphaRow.GetId(), betaRow.GetName(), betaRow.GetId()} {
		if _, _, ok := f.srv.ResolveRepo(name); !ok {
			t.Fatalf("ResolveRepo(%q) = false before removal", name)
		}
	}
	if _, err := f.srv.RemoveRepository(t.Context(), &sourcev1.RemoveRepositoryRequest{Repo: betaRow.GetId()}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{betaRow.GetName(), betaRow.GetId()} {
		if id, key, ok := f.srv.ResolveRepo(name); ok {
			t.Errorf("ResolveRepo(%q) = %q, %q, true for a removed repository, want false", name, id, key)
		}
	}
	for _, name := range []string{alphaRow.GetName(), alphaRow.GetId()} {
		if _, _, ok := f.srv.ResolveRepo(name); !ok {
			t.Errorf("ResolveRepo(%q) = false for a live repository", name)
		}
	}
}

// A commit authored one second after the epoch (torvalds/linux has one) is a clock that was
// never set: the repository's first_time, and the lake's first change, are the earliest commit
// that is not.
func TestRepoSummarySkipsEpochCommit(t *testing.T) {
	commit := func(t *testing.T, dir, author, date string) {
		t.Helper()
		gittest.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "c "+date, "--author="+author, "--date="+date)
	}
	serve := func(t *testing.T, commits ...[2]string) (*fixtureServer, string) {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "zero-dated")
		gittest.Git(t, "", "init", "-q", "-b", "main", dir)
		for _, c := range commits {
			commit(t, dir, c[0], c[1])
		}
		gittest.Git(t, dir, "tag", "v1")
		var s lake.Settings
		s.SetDefaults()
		s.Dir = filepath.Join(t.TempDir(), "lake")
		crawlInto(t, s, dir, false)
		return serveSettings(t, dir, s), gittest.Git(t, dir, "rev-parse", "HEAD")
	}
	summary := func(t *testing.T, f *fixtureServer) map[string]string {
		t.Helper()
		rows, err := callBuiltin(t, f.srv.Builtins(), "", "repo_summary", nil)
		if err != nil || len(rows) != 1 {
			t.Fatalf("repo_summary: %v %v", rows, err)
		}
		return rows[0]
	}
	authors := func(t *testing.T, f *fixtureServer, head string) map[string]*sourcev1.Owner {
		t.Helper()
		var got sourcev1.ListAuthorsResponse
		f.rest(t, "/v1/source/authors", url.Values{"commit": {head}}, &got)
		by := map[string]*sourcev1.Owner{}
		for _, a := range got.GetAuthors() {
			by[a.GetName()] = a
		}
		return by
	}
	const ann, bo = "Ann Lee <ann@example.com>", "Bo <bo@example.org>"

	t.Run("an author with an epoch commit and real ones keeps the real first", func(t *testing.T) {
		f, head := serve(t, [2]string{ann, "@1 +0000"}, [2]string{ann, "2025-01-01T00:00:00Z"}, [2]string{bo, "2025-03-01T08:00:00Z"})
		row := summary(t, f)
		if row["commits"] != "3" || row["first_time"] != "1735689600" || row["last_time"] != "1740816000" {
			t.Fatalf("repo_summary = %v, want 3 commits, first_time 1735689600 (Ann, 2025-01-01) and last_time 1740816000", row)
		}
		a := authors(t, f, head)["Ann Lee"]
		if a.GetCommits() != 2 || a.GetFirstTime().GetSeconds() != 1735689600 || a.GetLastTime().GetSeconds() != 1735689600 {
			t.Fatalf("Ann = %v, want 2 commits and first and last 1735689600", a)
		}
	})
	t.Run("an epoch-dated head over real history keeps the newest real last time", func(t *testing.T) {
		f, _ := serve(t, [2]string{ann, "2025-01-01T00:00:00Z"}, [2]string{bo, "2025-03-01T08:00:00Z"}, [2]string{bo, "@1 +0000"})
		row := summary(t, f)
		if row["commits"] != "3" || row["first_time"] != "1735689600" || row["last_time"] != "1740816000" {
			t.Fatalf("repo_summary = %v, want first_time 1735689600 and last_time 1740816000 (Bo, 2025-03-01), not empty", row)
		}
		var found sourcev1.SearchResponse
		f.rest(t, "/v1/source/search", url.Values{"text": {"Bo"}, "kinds": {"SEARCH_KIND_PERSON"}}, &found)
		if hits := found.GetGroups()[0].GetHits(); len(hits) != 1 || hits[0].GetPerson().GetLastTime().GetSeconds() != 1740816000 {
			t.Fatalf("person search for Bo = %v, want last_time 1740816000 (not the epoch commit)", hits)
		}
		var got sourcev1.ListRepositoriesResponse
		f.rest(t, "/v1/source/repositories", url.Values{"stats": {"true"}}, &got)
		for _, r := range got.GetRepositories() {
			if r.GetStats().GetLastChangeTime().GetSeconds() != 1740816000 {
				t.Fatalf("last_change_time = %v, want 1740816000", r.GetStats().GetLastChangeTime())
			}
		}
	})
	t.Run("a repository with only an epoch commit has no first or last time", func(t *testing.T) {
		f, head := serve(t, [2]string{ann, "@1 +0000"})
		row := summary(t, f)
		if row["commits"] != "1" || row["first_time"] != "" || row["last_time"] != "" {
			t.Fatalf("repo_summary = %v, want 1 commit and no first_time or last_time", row)
		}
		a := authors(t, f, head)["Ann Lee"]
		if a.GetCommits() != 1 || a.GetFirstTime() != nil || a.GetLastTime() != nil {
			t.Fatalf("Ann = %v, want 1 commit and no first or last time", a)
		}
	})
}

// TestLastFailureSkipsAShutdown: a job the shutdown cut short does not make a repository
// need attention; a real failure does, until a later job is done (#1149).
func TestLastFailureSkipsAShutdown(t *testing.T) {
	stopped := syncer.Job{State: syncer.StateFailed, Error: syncer.ErrStopped.Error()}
	failed := syncer.Job{State: syncer.StateFailed, Error: "fetch: no route"}
	done := syncer.Job{State: syncer.StateDone}
	running := syncer.Job{State: syncer.StateRunning}
	for _, c := range []struct {
		name string
		jobs []syncer.Job // newest first
		want string
	}{
		{"none", nil, ""},
		{"stopped alone", []syncer.Job{stopped}, ""},
		{"stopped after done", []syncer.Job{stopped, done}, ""},
		{"stopped after a real failure", []syncer.Job{stopped, failed}, "fetch: no route"},
		{"failed", []syncer.Job{failed, done}, "fetch: no route"},
		{"done after failed", []syncer.Job{done, failed}, ""},
		{"running over a failure", []syncer.Job{running, failed}, "fetch: no route"},
	} {
		if got := lastFailure(c.jobs); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestLastFailureStoppedWithCause(t *testing.T) {
	stopped := syncer.Job{State: syncer.StateFailed, Error: syncer.ErrStopped.Error() + ": write blob: no space left on device"}
	if got := lastFailure([]syncer.Job{stopped}); got != "" {
		t.Fatalf("a stop with its cause counts as a failure: %q", got)
	}
}

package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/syncer"
)

// runCLI runs ahto with a config file holding body and returns stdout.
func runCLI(t testing.TB, body string, args ...string) (string, error) {
	t.Helper()
	out, _, err := runCLI2(t, body, args...)
	return out, err
}

// runCLI2 is runCLI that also returns stderr.
func runCLI2(t testing.TB, body string, args ...string) (string, string, error) {
	t.Helper()
	for _, k := range []string{"ENV", "CONFIG", "LOG_LEVEL", "LOG_FORMAT", "LAKE_DIR"} {
		t.Setenv(EnvPrefix+k, "")
	}
	path := filepath.Join(t.TempDir(), "ahto.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	cmd := New("test")
	cmd.Writer, cmd.ErrWriter = &out, &errOut
	err := cmd.Run(t.Context(), append([]string{"ahto", "--config", path, "--log-level", "error"}, args...))
	return out.String(), errOut.String(), err
}

// ahto doctor fails on a Git older than 2.42.0, warns on one that may lack the
// CVE-2026-111760 fix and passes on a fixed one.
func TestDoctor(t *testing.T) {
	ctx := t.Context()
	for v, want := range map[string]git.CheckLevel{"2.41.0": git.CheckError, "2.55.0": git.CheckWarn, "2.56.1": git.CheckOK} {
		var s lake.Settings
		s.SetDefaults()
		s.Dir = t.TempDir()
		s.Git.Binary = gittest.FakeVersion(t, v)
		checks := doctor(ctx, s, agent.Dispatch{}, "")
		if len(checks) < 3 || checks[0].Name != "git" || checks[0].Level != want {
			t.Errorf("git %s: %+v", v, checks)
		}
		for _, c := range checks[1:] {
			if c.Level != git.CheckOK && !strings.HasPrefix(c.Name, "sandbox") {
				t.Errorf("git %s: %+v", v, c)
			}
		}
	}

	bin := gittest.FakeVersion(t, "2.41.0")
	out, err := runCLI(t, "lake:\n  git:\n    binary: "+bin+"\n", "doctor", "-o", "json")
	if err == nil || !strings.Contains(err.Error(), "1 of ") {
		t.Errorf("doctor with git 2.41.0: %v", err)
	}
	var checks []check
	if jerr := json.Unmarshal([]byte(out), &checks); jerr != nil || len(checks) < 4 {
		t.Errorf("doctor -o json = %q, %v", out, jerr)
	}

	// The sandbox group never fails doctor on a peer that does not use the sandbox, and
	// off Linux it says "not available".
	for _, c := range checkSandbox(agent.Dispatch{}) {
		if c.Level == git.CheckError || !strings.HasPrefix(c.Name, "sandbox") {
			t.Errorf("sandbox check on an unconfigured peer: %+v", c)
		}
		if runtime.GOOS != "linux" && !strings.Contains(c.Message, "not available on "+runtime.GOOS) {
			t.Errorf("sandbox check off Linux: %+v", c)
		}
	}

	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if c := checkLake(file); c.Level != git.CheckError {
		t.Errorf("a lake that is a file: %+v", c)
	}
}

func TestVersion(t *testing.T) {
	out, err := runCLI(t, "lake:\n  git:\n    binary: "+gittest.FakeVersion(t, "2.56.1")+"\n", "version")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ahto          test", "git           2.56.1", "duckdb        v", "lake schema   1", "channel       source"} {
		if !strings.Contains(out, want) {
			t.Errorf("version lacks %q:\n%s", want, out)
		}
	}
}

// ahto crawl --dry-run lists a local repository's refs and the selection, and writes
// nothing to the lake.
func TestCrawlDryRun(t *testing.T) {
	work := gittest.Init(t)
	c1 := gittest.Commit(t, work, "a.txt", "one\n", "one")
	gittest.Git(t, work, "tag", "-a", "v1.0", "-m", "v1.0")
	c2 := gittest.Commit(t, work, "a.txt", "two\n", "two")
	gittest.Git(t, work, "branch", "dev", c1)
	lakeDir := filepath.Join(t.TempDir(), "lake")

	out, err := runCLI(t, "", "--lake", lakeDir, "crawl", "--dry-run", "--tag", "v*", "-o", "json", work)
	if err != nil {
		t.Fatal(err)
	}
	var docs []planDoc
	if err := json.Unmarshal([]byte(out), &docs); err != nil || len(docs) != 1 {
		t.Fatalf("crawl -o json = %q, %v", out, err)
	}
	d := docs[0]
	if d.Scheme != "file" || d.Head != "normal" || d.Baseline != "refs/heads/main" || string(d.HeadOID) != c2 || d.Advertised != 3 || len(d.Refs) != 2 {
		t.Errorf("plan = %+v", d)
	}
	if d.Refs[1].Name != "refs/tags/v1.0" || string(d.Refs[1].Peeled) != c1 {
		t.Errorf("tag = %+v", d.Refs[1])
	}
	if _, err := os.Stat(lakeDir); !os.IsNotExist(err) {
		t.Errorf("a dry run touched the lake: %v", err)
	}

	out, err = runCLI(t, "", "crawl", "--dry-run", "-o", "csv", work)
	if err != nil || !strings.HasPrefix(out, "REPOSITORY,KIND,NAME,OID,PEELED\n") || !strings.Contains(out, ",ref,refs/heads/main,"+c2) {
		t.Errorf("crawl -o csv = %q, %v", out, err)
	}

	if _, err := runCLI(t, "", "crawl", "--dry-run", "--branch", "nope", work); err == nil || !strings.Contains(err.Error(), `--branch "nope" matches no advertised ref`) {
		t.Errorf("a branch matching nothing: %v", err)
	}
	if _, err := runCLI(t, "lake:\n  git:\n    allow_local: false\n", "crawl", "--dry-run", work); err == nil {
		t.Error("a local path was crawled with allow_local off")
	}
}

// A crawl writes the lake; a second crawl of the same refs is unchanged; repo, storage and
// query read what it wrote; repo rm hides the repository from list and from the views.
func TestCrawlRepoQuery(t *testing.T) {
	work := gittest.Init(t)
	gittest.Commit(t, work, "a.txt", "one\n", "one")
	gittest.Commit(t, work, "b/c.txt", "two\n", "two")
	lakeDir := filepath.Join(t.TempDir(), "lake")
	ahto := func(args ...string) string {
		t.Helper()
		out, err := runCLI(t, "", append([]string{"--lake", lakeDir}, args...)...)
		if err != nil {
			t.Fatalf("ahto %s: %v", strings.Join(args, " "), err)
		}
		return out
	}

	if _, err := runCLI(t, "", "--lake", lakeDir, "repo", "list"); !errors.Is(err, lake.ErrNoLake) {
		t.Fatalf("repo list before any crawl: %v", err)
	}
	if out := ahto("crawl", work); !strings.Contains(out, " published ") {
		t.Fatalf("first crawl:\n%s", out)
	}
	// --sync-every is checked before anything runs, and saved in the lake's sync.json for
	// ahto serve; the first crawl gave none, so its repository has no entry.
	if _, err := os.Stat(filepath.Join(lakeDir, syncer.ScheduleFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a crawl without --sync-every wrote the schedule: %v", err)
	}
	for _, bad := range []string{"10s", "soon", "31d"} {
		if _, err := runCLI(t, "", "--lake", lakeDir, "crawl", "--sync-every", bad, work); err == nil || !strings.Contains(err.Error(), "--sync-every") {
			t.Errorf("--sync-every %s: %v", bad, err)
		}
	}
	if out := ahto("crawl", "--sync-every", "2h", work); !strings.Contains(out, " unchanged ") {
		t.Fatalf("second crawl:\n%s", out)
	}
	b, err := os.ReadFile(filepath.Join(lakeDir, syncer.ScheduleFile))
	if err != nil || !strings.Contains(string(b), `"interval_seconds": 7200`) {
		t.Fatalf("--sync-every 2h saved %s, %v", b, err)
	}

	var repos []repoDoc
	if err := json.Unmarshal([]byte(ahto("repo", "list", "-o", "json")), &repos); err != nil || len(repos) != 1 {
		t.Fatalf("repo list: %v %+v", err, repos)
	}
	var show repoShowDoc
	if err := json.Unmarshal([]byte(ahto("repo", "show", "-o", "json", repos[0].RepoID)), &show); err != nil {
		t.Fatal(err)
	}
	if len(show.Refs) != 1 || refName(show.Refs[0]) != "refs/heads/main" || len(show.Runs) != 2 || len(show.RemoteURLs) != 1 {
		t.Fatalf("repo show: %+v", show)
	}

	var tables []query.Table
	if err := json.Unmarshal([]byte(ahto("query", "tables", "-o", "json")), &tables); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int64{}
	for _, tb := range tables {
		counts[tb.Name] = tb.Rows
	}
	if counts[lake.TableCommits] != 2 || counts[lake.TableCrawlRuns] != 2 || counts[lake.TableBlobs] != 2 {
		t.Fatalf("query tables: %v", counts)
	}
	if out := ahto("query", "sql", "-o", "csv", "SELECT count(*) AS n FROM commits"); out != "n\n2\n" {
		t.Fatalf("query sql = %q", out)
	}
	if out := ahto("storage", "status"); !strings.Contains(out, "repositories") || !strings.Contains(out, "commits") {
		t.Fatalf("storage status:\n%s", out)
	}

	ahto("repo", "rm", repos[0].Name)
	if err := json.Unmarshal([]byte(ahto("repo", "list", "-o", "json")), &repos); err != nil || len(repos) != 0 {
		t.Fatalf("repo list after rm: %v %+v", err, repos)
	}
	if out := ahto("query", "sql", "-o", "csv", "SELECT count(*) AS n FROM crawl_runs"); out != "n\n0\n" {
		t.Fatalf("crawl_runs after rm = %q", out)
	}
	if _, err := runCLI(t, "", "--lake", lakeDir, "repo", "rm", repos0(t, lakeDir)); err == nil {
		t.Error("a removed repository was removed twice")
	}
}

// repos0 is the id of the lake's first repository, removed or not.
func repos0(t *testing.T, lakeDir string) string {
	t.Helper()
	out, err := runCLI(t, "", "--lake", lakeDir, "repo", "list", "--all", "-o", "json")
	var repos []repoDoc
	if err != nil || json.Unmarshal([]byte(out), &repos) != nil || len(repos) == 0 {
		t.Fatalf("repo list --all: %v %q", err, out)
	}
	return repos[0].RepoID
}

// Every crawl argument is checked before any git process starts, and a bad one is named
// as typed, in one line, without the absolute path it resolves to.
func TestCrawlBadArgs(t *testing.T) {
	work := gittest.Init(t)
	gittest.Commit(t, work, "a.txt", "one\n", "one")
	cwd := t.TempDir()
	t.Chdir(cwd)
	if err := os.Mkdir("plain", 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("file.txt", nil, 0o600); err != nil {
		t.Fatal(err)
	}

	// A fake git that leaves a mark proves nothing ran.
	mark := filepath.Join(t.TempDir(), "ran")
	fake := gittest.FakeGit(t, "touch '"+mark+"'; echo 'git version 2.56.1'")
	for arg, want := range map[string]string{
		"crawl":    `crawl: "crawl" is not a URL and no directory by that name exists`,
		"plain":    `crawl: "plain" is a directory but not a git repository`,
		"file.txt": `crawl: "file.txt" is a file, not a URL or a git repository`,
	} {
		out, err := runCLI(t, "lake:\n  git:\n    binary: "+fake+"\n", "crawl", "--dry-run", work, arg)
		if err == nil || err.Error() != want || out != "" {
			t.Errorf("crawl %s: out %q, err %v; want %q", arg, out, err, want)
		}
		if _, serr := os.Stat(mark); serr == nil {
			t.Fatalf("crawl %s ran git before checking its arguments", arg)
		}
	}

	// A directory that looks like a bare repository but is not one: git fails, and the
	// message is one ahto line.
	if err := os.MkdirAll(filepath.Join("fake.git", "objects"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("fake.git", "HEAD"), []byte("junk\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := runCLI(t, "", "crawl", "--dry-run", "fake.git")
	if err == nil || !strings.HasPrefix(err.Error(), `crawl: "fake.git" is not a git repository git can read`) ||
		strings.Contains(err.Error(), "\n") || strings.Contains(err.Error(), cwd) {
		t.Errorf("crawl fake.git: %v", err)
	}
}

// Crawling a public remote: golang/example is small and has one branch.
func TestCrawlDryRunNetwork(t *testing.T) {
	gittest.Network(t)
	out, err := runCLI(t, "", "crawl", "--dry-run", "-o", "jsonl", "https://user:secret@github.com/golang/example?token=x")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "secret") || strings.Contains(out, "token") || !strings.Contains(out, `"name":"refs/heads/master"`) {
		t.Errorf("crawl -o jsonl = %s", out)
	}
}

// lake.locations sends a repository to its location's lake, by the repository or by a
// directory (organization) above it; the rest goes to lake.dir; --lake on the command
// line beats them all.
func TestCrawlLocations(t *testing.T) {
	work := gittest.Init(t)
	gittest.Commit(t, work, "a.txt", "one\n", "one")
	other := gittest.Init(t)
	gittest.Commit(t, other, "b.txt", "two\n", "two")
	tmp := t.TempDir()
	def, byRepo, byOrg, flag := filepath.Join(tmp, "default"), filepath.Join(tmp, "repo"), filepath.Join(tmp, "org"), filepath.Join(tmp, "flag")
	config := fmt.Sprintf("lake:\n  dir: %s\n  locations:\n    - dir: %s\n      repos: [%s]\n    - dir: %s\n      orgs: [%s]\n",
		def, byRepo, work, byOrg, filepath.Dir(other))
	repos := func(dir string) int {
		t.Helper()
		out, err := runCLI(t, "", "--lake", dir, "repo", "list", "-o", "json")
		if err != nil {
			t.Fatalf("repo list in %s: %v", dir, err)
		}
		var docs []repoDoc
		if err := json.Unmarshal([]byte(out), &docs); err != nil {
			t.Fatal(err)
		}
		return len(docs)
	}

	if _, err := runCLI(t, config, "crawl", work, other); err != nil {
		t.Fatal(err)
	}
	if repos(byRepo) != 1 || repos(byOrg) != 1 {
		t.Error("each repository should be in its own location's lake")
	}
	if _, err := os.Stat(def); !os.IsNotExist(err) {
		t.Errorf("lake.dir was written although every repository has a location: %v", err)
	}
	if _, err := runCLI(t, config, "--lake", flag, "crawl", work, other); err != nil {
		t.Fatal(err)
	}
	if repos(flag) != 2 {
		t.Error("--lake should take both repositories")
	}
	if _, err := runCLI(t, config+"    - dir: "+def+"\n      repos: [nope]\n", "crawl", "--dry-run", work); err == nil || !strings.Contains(err.Error(), "lake.locations[2]") {
		t.Errorf("a bad location: %v", err)
	}
}

// With the publish API token, account id and bucket set, doctor reads the bucket's lifecycle
// through the Cloudflare API and warns when no rule aborts incomplete multipart uploads; with
// nothing set it stays quiet.
func TestDoctorBucketLifecycle(t *testing.T) {
	ctx := t.Context()
	if _, ok := checkBucket(ctx, func(string) string { return "" }); ok {
		t.Fatal("checkBucket ran with no publish settings")
	}
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/accounts/acc/r2/buckets/lake/lifecycle" || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("request %s auth %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	old := publishAPIBase
	publishAPIBase = srv.URL
	t.Cleanup(func() { publishAPIBase = old })
	env := map[string]string{envPublishAPIToken: "tok", envPublishAccountID: "acc", envPublishBucket: "lake"}
	get := func(k string) string { return env[k] }
	rule := func(secs int) string {
		return fmt.Sprintf(`{"success":true,"result":{"rules":[{"enabled":true,"conditions":{"prefix":""},`+
			`"abortMultipartUploadsTransition":{"condition":{"maxAge":%d,"type":"Age"}}}]}}`, secs)
	}
	for b, want := range map[string]git.CheckLevel{
		`{"success":true,"result":{"rules":[]}}`: git.CheckWarn, rule(3 * 86400): git.CheckOK, rule(30 * 86400): git.CheckWarn,
		`{"success":false,"errors":[{"message":"denied"}]}`: git.CheckWarn,
	} {
		body = b
		c, ok := checkBucket(ctx, get)
		if !ok || c.Level != want {
			t.Errorf("answer %q: %+v ok=%v, want %s", b, c, ok, want)
		}
	}
}

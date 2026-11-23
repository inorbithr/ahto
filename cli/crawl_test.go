package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0x19/ahto/src/git"
	"github.com/0x19/ahto/src/git/gittest"
	"github.com/0x19/ahto/src/lake"
)

// runCLI runs ahto with a config file holding body and returns stdout.
func runCLI(t *testing.T, body string, args ...string) (string, error) {
	t.Helper()
	for _, k := range []string{"ENV", "CONFIG", "LOG_LEVEL", "LOG_FORMAT", "LAKE_DIR"} {
		t.Setenv(EnvPrefix+k, "")
	}
	path := filepath.Join(t.TempDir(), "ahto.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd := New("test")
	cmd.Writer, cmd.ErrWriter = &out, &bytes.Buffer{}
	err := cmd.Run(t.Context(), append([]string{"ahto", "--config", path, "--log-level", "error"}, args...))
	return out.String(), err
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
		checks := doctor(ctx, s)
		if len(checks) != 3 || checks[0].Name != "git" || checks[0].Level != want {
			t.Errorf("git %s: %+v", v, checks)
		}
		for _, c := range checks[1:] {
			if c.Level != git.CheckOK {
				t.Errorf("git %s: %+v", v, c)
			}
		}
	}

	bin := gittest.FakeVersion(t, "2.41.0")
	out, err := runCLI(t, "lake:\n  git:\n    binary: "+bin+"\n", "doctor", "-o", "json")
	if err == nil || !strings.Contains(err.Error(), "1 of 3 checks failed") {
		t.Errorf("doctor with git 2.41.0: %v", err)
	}
	var checks []check
	if jerr := json.Unmarshal([]byte(out), &checks); jerr != nil || len(checks) != 3 {
		t.Errorf("doctor -o json = %q, %v", out, jerr)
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
	for _, want := range []string{"ahto         test", "git          2.56.1", "duckdb       v", "lake schema  1"} {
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
	if _, err := runCLI(t, "", "crawl", work); err == nil {
		t.Error("crawl without --dry-run did not refuse")
	}
	if _, err := runCLI(t, "lake:\n  git:\n    allow_local: false\n", "crawl", "--dry-run", work); err == nil {
		t.Error("a local path was crawled with allow_local off")
	}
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

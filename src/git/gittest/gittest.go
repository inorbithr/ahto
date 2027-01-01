// Package gittest builds Git repositories for tests with the real git binary, and
// holds the skips that tests needing git or the network share.
package gittest

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// RequireGit skips a test when no git binary is in PATH.
func RequireGit(t testing.TB) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not in PATH")
	}
}

// Network skips a test that reaches a public remote unless AHTO_TEST_NETWORK=1.
func Network(t testing.TB) {
	t.Helper()
	if os.Getenv("AHTO_TEST_NETWORK") != "1" {
		t.Skip("set AHTO_TEST_NETWORK=1 to run tests that fetch from public remotes")
	}
	RequireGit(t)
}

// env is a fixed environment, so a fixture is the same on every machine: no user or
// system config, a fixed author and fixed dates.
func env() []string {
	return []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.TempDir(),
		"LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		// No upkeep in the background after a commit: it adds and removes files while a test copies
		// the repository. src/git switches it off for ahto's own calls.
		"GIT_CONFIG_COUNT=2",
		"GIT_CONFIG_KEY_0=gc.auto", "GIT_CONFIG_VALUE_0=0",
		"GIT_CONFIG_KEY_1=maintenance.auto", "GIT_CONFIG_VALUE_1=false",
		"GIT_AUTHOR_NAME=ahto test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=ahto test", "GIT_COMMITTER_EMAIL=test@example.com",
		"GIT_AUTHOR_DATE=2026-01-02T03:04:05Z", "GIT_COMMITTER_DATE=2026-01-02T03:04:05Z",
	}
}

// Git runs git in dir and returns its trimmed stdout; it fails the test on an error.
func Git(t testing.TB, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...) //nolint:gosec // test fixtures run git with arguments from the test
	cmd.Dir = dir
	cmd.Env = env()
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, stderr.String())
	}
	return strings.TrimSpace(string(out))
}

// Init creates a repository with main as its first branch in a new directory and
// returns its path. args go to git init, for example "--bare" or
// "--object-format=sha256".
func Init(t testing.TB, args ...string) string {
	t.Helper()
	RequireGit(t)
	dir := filepath.Join(t.TempDir(), "repo")
	Git(t, "", append([]string{"init", "-q", "-b", "main"}, append(args, dir)...)...)
	return dir
}

// Commit writes content to file in the work tree dir, commits it and returns the
// commit id.
func Commit(t testing.TB, dir, file, content, msg string) string {
	t.Helper()
	p := filepath.Join(dir, file)
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	Git(t, dir, "add", "--", file)
	Git(t, dir, "commit", "-q", "-m", msg)
	return Git(t, dir, "rev-parse", "HEAD")
}

// Bare clones the repository at src into a new bare repository with every ref and
// returns its path.
func Bare(t testing.TB, src string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "bare.git")
	Git(t, "", "clone", "-q", "--mirror", "--", src, dir)
	return dir
}

// FakeGit writes a shell script standing in for git and returns its path. It skips on
// Windows.
func FakeGit(t testing.TB, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake git scripts need a POSIX shell")
	}
	p := filepath.Join(t.TempDir(), "git")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil { //nolint:gosec // a test script must be executable
		t.Fatal(err)
	}
	return p
}

// FakeVersion is a fake git that prints "git version v" and ignores its arguments.
func FakeVersion(t testing.TB, v string) string {
	t.Helper()
	return FakeGit(t, "echo 'git version "+v+"'")
}

// LsTree is `git ls-tree -r` of paths at rev, one "<mode> <oid> <path>" line per entry,
// with paths unquoted. Tests compare the lake with it.
func LsTree(t testing.TB, dir, rev string, paths ...string) []string {
	t.Helper()
	return lines(Git(t, dir, append([]string{"-c", "core.quotePath=false", "ls-tree", "-r", "--format=%(objectmode) %(objectname) %(path)", rev, "--"}, paths...)...))
}

// Log is the ids of `git log --no-renames --first-parent` of path from rev, newest
// first. Tests compare the lake's history with it.
func Log(t testing.TB, dir, rev, path string) []string {
	t.Helper()
	return lines(Git(t, dir, "log", "--no-renames", "--first-parent", "--format=%H", rev, "--", path))
}

func lines(out string) []string {
	if out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

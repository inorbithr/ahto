package cli

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestClaudeProject(t *testing.T) {
	if got := claudeProject("/work/my.repo_1"); got != "-work-my-repo-1" {
		t.Errorf("claudeProject = %q", got)
	}
}

func touch(t *testing.T, path string, age time.Duration) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-age)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

// TestBackfillDiscovery: the newest N transcripts of this directory's project, none of
// another project's or a subagent's; the newest N rollouts; one session by id.
func TestBackfillDiscovery(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "projects", claudeProject("/work/app"))
	for i, id := range []string{"a", "b", "c"} {
		touch(t, filepath.Join(proj, id+".jsonl"), time.Duration(i+1)*time.Hour)
	}
	touch(t, filepath.Join(proj, "a", "subagents", "agent-1.jsonl"), time.Minute)
	touch(t, filepath.Join(dir, "projects", "-other", "z.jsonl"), time.Minute)

	ids := func(fs []sessionFile) (out []string) {
		for _, f := range fs {
			out = append(out, f.id)
		}
		return out
	}
	eq := func(got, want []string) bool {
		if len(got) != len(want) {
			return false
		}
		for i := range got {
			if got[i] != want[i] {
				return false
			}
		}
		return true
	}
	if got := ids(claudeSessions(dir, "/work/app", "", 2)); !eq(got, []string{"a", "b"}) {
		t.Errorf("newest 2 = %v, want [a b]", got)
	}
	if got := ids(claudeSessions(dir, "/work/app", "z", 20)); !eq(got, []string{"z"}) {
		t.Errorf("by id in another project = %v, want [z]", got)
	}
	if got := claudeSessions(dir, "/nowhere", "", 20); len(got) != 0 {
		t.Errorf("an unknown project = %v", got)
	}

	cdir := t.TempDir()
	const u1, u2 = "019c0000-0000-7000-8000-000000000001", "019c0000-0000-7000-8000-000000000002"
	touch(t, filepath.Join(cdir, "sessions", "2026", "12", "01", "rollout-2026-12-01T10-00-00-"+u1+".jsonl"), 2*time.Hour)
	touch(t, filepath.Join(cdir, "sessions", "2026", "12", "02", "rollout-2026-12-02T10-00-00-"+u2+".jsonl"), time.Hour)
	touch(t, filepath.Join(cdir, "sessions", "2026", "12", "02", "notes.jsonl"), time.Minute)
	if got := ids(codexSessions(cdir, "", 20)); !eq(got, []string{u2, u1}) {
		t.Errorf("codex newest = %v", got)
	}
	if got := ids(codexSessions(cdir, u1, 20)); !eq(got, []string{u1}) {
		t.Errorf("codex by id = %v", got)
	}
}

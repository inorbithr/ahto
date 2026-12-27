package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestPrintableShowsNoControlBytes(t *testing.T) {
	if got := printable("a\x1b[2Jb\nc\x00"); strings.ContainsAny(got, "\x1b\n\x00") || got != "a?[2Jb?c?" {
		t.Errorf("printable = %q", got)
	}
}

// ahto task role: every call opens the store in its own process, so the holder, the lease
// and the handoff log come back from disk each time, as for a session that starts after a
// restart. Two sessions cannot hold the role; the owner's takeover is kept in the log.
func TestTaskRoleCommand(t *testing.T) {
	conf := "tasks:\n  path: " + filepath.Join(t.TempDir(), "a.duckdb") + "\n"
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	ahto := taskCLI(t, conf)

	claimed := ahto("role", "claim", "term", "lead", "--session", "s-one", "--name", "Lead")
	if !strings.Contains(claimed, "term/lead: claimed, lease token kept in ") || !strings.Contains(claimed, "holder Lead (session s-one)") {
		t.Errorf("claim:\n%s", claimed)
	}
	// The token is in a file only its owner can read, and in no answer.
	path := regexp.MustCompile(`kept in (\S+);`).FindStringSubmatch(claimed)
	if path == nil || !strings.HasPrefix(path[1], state) {
		t.Fatalf("no token file in %q", claimed)
	}
	if fi, err := os.Stat(path[1]); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("token file: %v, %v", fi, err)
	}
	raw, _ := os.ReadFile(path[1])
	fields := strings.Fields(string(raw))
	if len(fields) != 2 || fields[1] != "1" {
		t.Fatalf("token file holds %q: want the token and its epoch", raw)
	}
	token := fields[0]
	if len(token) != 64 {
		t.Fatalf("token file holds %q", raw)
	}
	defer func() {
		if strings.Contains(claimed, token) {
			t.Error("the claim printed the token")
		}
	}()
	if out := ahto("role", "claim", "term", "lead", "--session", "s-one", "-o", "json"); strings.Contains(out, token) {
		t.Errorf("a renewal printed the token:\n%s", out)
	}
	if out := ahto("role", "claim", "term", "lead", "--session", "s-one"); !strings.Contains(out, "renewed") {
		t.Errorf("renewal:\n%s", out)
	}
	_, err := runCLI(t, conf, "task", "role", "claim", "term", "lead", "--session", "s-two")
	if err == nil || !strings.Contains(err.Error(), "held by Lead (session s-one), alive") {
		t.Fatalf("a second claim while the lease is live: %v", err)
	}
	// A session with no token file cannot write, whatever its label.
	if _, err := runCLI(t, conf, "task", "role", "note", "term", "lead", "--session", "s-three", "stray"); err == nil || !strings.Contains(err.Error(), "no lease token") {
		t.Fatalf("a note without a token: %v", err)
	}
	if _, err := runCLI(t, conf, "task", "role", "note", "term", "lead", "--session", "s-one", "--token", strings.Repeat("0", 64), "stray"); err == nil || !strings.Contains(err.Error(), "token is missing or wrong") {
		t.Fatalf("a note with a wrong token: %v", err)
	}
	ahto("role", "note", "term", "lead", "--session", "s-other", "--token", token, "--kind", "decision", "--key", "d-1", "from the token alone")
	if _, err := runCLI(t, conf, "task", "role", "note", "term", "lead", "--session", "s-one", "--epoch", "9", "wrong epoch"); err == nil || !strings.Contains(err.Error(), "role_stale") {
		t.Fatalf("a note at a wrong epoch: %v", err)
	}
	ahto("role", "note", "term", "lead", "--session", "s-one", "--kind", "pending", "--key", "p-1", "--state", "blocked",
		"--blocked-on", "apr_123", "--ref", "ask:apr_123", "waiting", "for", "the", "owner")
	if _, err := runCLI(t, conf, "task", "role", "note", "term", "lead", "--session", "s-two", "stray line"); err == nil || !strings.Contains(err.Error(), "no lease token") {
		t.Fatalf("a note by a session that does not hold the role: %v", err)
	}
	out := ahto("role", "show", "term", "lead")
	for _, want := range []string{"holder Lead (session s-one), lease until", "pending", "p-1", "blocked", "waiting for the owner"} {
		if !strings.Contains(out, want) {
			t.Errorf("show lacks %q:\n%s", want, out)
		}
	}
	if out := ahto("role", "show", "term", "lead", "-o", "json"); !strings.Contains(out, `"blocked_on": "apr_123"`) || !strings.Contains(out, `"session": "s-one"`) || strings.Contains(out, token) {
		t.Errorf("show json:\n%s", out)
	}
	if _, err := runCLI(t, conf, "task", "role", "takeover", "term", "lead", "--session", "s-two"); err == nil {
		t.Error("a takeover needs a reason")
	}
	if out := ahto("role", "takeover", "term", "lead", "--session", "s-two", "--reason", "s-one is stuck"); !strings.Contains(out, "taken over from session s-one") {
		t.Errorf("takeover:\n%s", out)
	}
	if out := ahto("role", "show", "term", "lead", "-o", "json"); !strings.Contains(out, `"epoch": "2"`) && !strings.Contains(out, `"epoch": 2`) {
		t.Errorf("epoch after the takeover:\n%s", out)
	}
	hist := ahto("export")
	if strings.Contains(hist, token) {
		t.Error("the export holds the token")
	}
	for _, want := range []string{"taken over by s-two, epoch 2: s-one is stuck", `\"person\":\"local\"`} {
		if !strings.Contains(hist, want) {
			t.Errorf("history lacks %q:\n%s", want, hist)
		}
	}
	ahto("role", "release", "term", "lead", "--session", "s-two")
	if out := ahto("role", "show", "term", "lead"); !strings.Contains(out, "holder free") {
		t.Errorf("after release:\n%s", out)
	}
}

// A role names its parent at the first claim; show lists the child roles and, with
// --subtree, every descendant.
func TestTaskRoleParentAndChildren(t *testing.T) {
	conf := "tasks:\n  path: " + filepath.Join(t.TempDir(), "a.duckdb") + "\n"
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	ahto := taskCLI(t, conf)
	ahto("role", "claim", "term", "lead", "--session", "s-lead", "--name", "Lead")
	if _, err := runCLI(t, conf, "task", "role", "claim", "term", "w1", "--session", "s-w1", "--parent", "term/ghost"); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("unknown parent: %v", err)
	}
	ahto("role", "claim", "term", "w1", "--session", "s-w1", "--name", "Worker", "--parent", "term/lead")
	ahto("role", "claim", "term", "sub", "--session", "s-sub", "--parent", "term/w1")
	out := ahto("role", "show", "term", "lead")
	if !strings.Contains(out, "child term/w1: holder Worker, held, lease until") || strings.Contains(out, "term/sub") {
		t.Errorf("show:\n%s", out)
	}
	if out := ahto("role", "show", "term", "lead", "--subtree"); !strings.Contains(out, "  child term/sub:") {
		t.Errorf("show --subtree:\n%s", out)
	}
}

// A lesson is shown to the holder's session only, and an export says when it left lessons out.
func TestTaskRoleLesson(t *testing.T) {
	conf := "tasks:\n  path: " + filepath.Join(t.TempDir(), "a.duckdb") + "\n"
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	ahto := taskCLI(t, conf)
	ahto("role", "claim", "term", "lead", "--session", "s-lead")
	ahto("role", "note", "term", "lead", "--session", "s-lead", "--kind", "lesson", "--key", "l-1", "--on", "start", "--on", "command:git push", "--on", "file:src/**",
		"--said", "never push on a Friday", "--ref", "ask:ask-1", "--expires", "2027-01-31T00:00:00Z", "do not push on a Friday")
	if _, err := runCLI(t, conf, "task", "role", "note", "term", "lead", "--session", "s-lead", "--kind", "lesson", "--on", "sometimes", "x"); err == nil || !strings.Contains(err.Error(), "--on") {
		t.Errorf("a wrong --on: %v", err)
	}
	const words = "do not push on a Friday"
	if out := ahto("role", "show", "term", "lead"); strings.Contains(out, words) || !strings.Contains(out, "lessons not shown: 1;") {
		t.Errorf("show without the session:\n%s", out)
	}
	if out := ahto("role", "show", "term", "lead", "--session", "s-lead"); !strings.Contains(out, words) || strings.Contains(out, "not shown") {
		t.Errorf("show for the holder:\n%s", out)
	}
	if out := ahto("role", "show", "term", "lead", "--include-private", "-o", "json"); !strings.Contains(out, words) || !strings.Contains(out, `"git push"`) || !strings.Contains(out, "2027-01-31") {
		t.Errorf("show --include-private:\n%s", out)
	}
	file := filepath.Join(t.TempDir(), "all.json")
	for _, c := range []struct {
		args []string
		want bool
	}{{[]string{"export", file}, false}, {[]string{"export", "--include-private", file}, true}} {
		_, said, err := runCLI2(t, conf, append([]string{"task"}, c.args...)...)
		if err != nil || strings.Contains(said, "private lessons left out: 1;") == c.want {
			t.Errorf("%v: %v, stderr %q", c.args, err, said)
		}
		raw, err := os.ReadFile(file)
		if err != nil || strings.Contains(string(raw), words) != c.want {
			t.Errorf("%v: %v, the lesson is in it: %v", c.args, err, !c.want)
		}
	}
}

// Forgetting for good: the holder with its session, the owner with --include-private. Each
// command opens the store itself, so the next one has already written the file anew.
func TestTaskRoleForget(t *testing.T) {
	conf := "tasks:\n  path: " + filepath.Join(t.TempDir(), "a.duckdb") + "\n"
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	ahto := taskCLI(t, conf)
	ahto("role", "claim", "term", "lead", "--session", "s-one")
	for _, text := range []string{"zebra one", "zebra two"} {
		ahto("role", "note", "term", "lead", "--session", "s-one", "--kind", "decision", "--key", "gone", text)
	}
	ahto("role", "note", "term", "lead", "--session", "s-one", "--key", "owner", "zebra three")
	ahto("role", "note", "term", "lead", "--session", "s-one", "--key", "kept", "stays here")
	if _, err := runCLI(t, conf, "task", "role", "forget", "term", "lead", "--session", "s-two", "--key", "gone"); err == nil || !strings.Contains(err.Error(), "no lease token") {
		t.Errorf("a stranger: %v", err)
	}
	if out := ahto("role", "forget", "term", "lead", "--session", "s-one", "--key", "gone"); !strings.Contains(out, "forgotten: 2 notes; words forgotten since ") || !strings.Contains(out, "decision") {
		t.Errorf("the holder:\n%s", out)
	}
	if out := ahto("role", "forget", "term", "lead", "--include-private", "--key", "owner"); !strings.Contains(out, "forgotten: 1 notes") {
		t.Errorf("the owner:\n%s", out)
	}
	if out := ahto("role", "show", "term", "lead"); strings.Contains(out, "zebra") || !strings.Contains(out, "stays here") || strings.Contains(out, "leave the store's file") {
		t.Errorf("show:\n%s", out)
	}
}

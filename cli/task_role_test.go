package cli

import (
	"path/filepath"
	"strings"
	"testing"
)

// ahto task role: every call opens the store in its own process, so the holder, the lease
// and the handoff log come back from disk each time, as for a session that starts after a
// restart. Two sessions cannot hold the role; the owner's takeover is kept in the log.
func TestTaskRoleCommand(t *testing.T) {
	conf := "tasks:\n  path: " + filepath.Join(t.TempDir(), "a.duckdb") + "\n"
	ahto := taskCLI(t, conf)

	if out := ahto("role", "claim", "term", "lead", "--session", "s-one", "--name", "Lead"); !strings.Contains(out, "term/lead: claimed; holder Lead (session s-one)") {
		t.Errorf("claim:\n%s", out)
	}
	if out := ahto("role", "claim", "term", "lead", "--session", "s-one"); !strings.Contains(out, "renewed") {
		t.Errorf("renewal:\n%s", out)
	}
	_, err := runCLI(t, conf, "task", "role", "claim", "term", "lead", "--session", "s-two")
	if err == nil || !strings.Contains(err.Error(), "held by Lead (session s-one), alive") {
		t.Fatalf("a second claim while the lease is live: %v", err)
	}
	ahto("role", "note", "term", "lead", "--session", "s-one", "--kind", "pending", "--key", "p-1", "--state", "blocked",
		"--blocked-on", "apr_123", "--ref", "ask:apr_123", "waiting", "for", "the", "owner")
	if _, err := runCLI(t, conf, "task", "role", "note", "term", "lead", "--session", "s-two", "stray line"); err == nil || !strings.Contains(err.Error(), "held by") {
		t.Fatalf("a note by a session that does not hold the role: %v", err)
	}
	out := ahto("role", "show", "term", "lead")
	for _, want := range []string{"holder Lead (session s-one), lease until", "pending", "p-1", "blocked", "waiting for the owner"} {
		if !strings.Contains(out, want) {
			t.Errorf("show lacks %q:\n%s", want, out)
		}
	}
	if out := ahto("role", "show", "term", "lead", "-o", "json"); !strings.Contains(out, `"blocked_on": "apr_123"`) || !strings.Contains(out, `"session": "s-one"`) {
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

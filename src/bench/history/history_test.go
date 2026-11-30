package history

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWinners(t *testing.T) {
	top, n, next := winners(map[string]int{"a": 3, "b": 5, "c": 5, "d": 4})
	if strings.Join(top, ",") != "b,c" || n != 5 || next != 4 {
		t.Fatalf("got %v %d %d", top, n, next)
	}
	if top, n, next := winners(map[string]int{"x": 1}); len(top) != 1 || n != 1 || next != 0 {
		t.Fatalf("one key: got %v %d %d", top, n, next)
	}
}

func TestAcceptsAndGrade(t *testing.T) {
	commit := Task{Family: Regression}
	file := Task{Family: HotSpot}
	author := Task{Family: Ownership}
	id := "0123456789abcdef0123456789abcdef01234567"
	cases := []struct {
		t      Task
		accept []string
		answer string
		want   bool
	}{
		{commit, []string{id}, "0123456", true},
		{commit, []string{id}, "012345", false}, // too short to be one commit
		{commit, []string{id}, strings.ToUpper(id), true},
		{commit, []string{id}, "1234567", false},
		{file, []string{"src/net/http/server.go"}, "./src/net/http/server.go", true},
		{file, []string{"src/net/http/server.go"}, "server.go", false},
		{author, []string{"ada lovelace", "ada@example.com"}, "Ada Lovelace", true},
		{author, []string{"ada lovelace", "ada@example.com"}, "Someone <ADA@example.com>", true},
		{author, []string{"ada lovelace", "ada@example.com"}, "Ada", false},
		{author, []string{"ada lovelace"}, "", false},
	}
	for _, c := range cases {
		if got := Accepts(c.t, Truth{Accept: c.accept}, c.answer); got != c.want {
			t.Errorf("%s %q: got %t", c.t.Family, c.answer, got)
		}
	}

	tr := Truth{Accept: []string{id}}
	reply := "I looked.\nANSWER: {\"commit\": \"ffffff1\"}\nOn second thought:\n**ANSWER:** {\"commit\": \"0123456789\"}\n"
	if g := GradeReply(commit, tr, reply); !g.Pass || g.Answer != "0123456789" {
		t.Fatalf("the last ANSWER line counts: %+v", g)
	}
	if g := GradeReply(commit, tr, "it is 0123456789"); g.Pass || g.Answer != "" {
		t.Fatalf("no ANSWER line: %+v", g)
	}
	if g := GradeReply(commit, tr, `ANSWER: {"file": "0123456789"}`); g.Pass {
		t.Fatalf("the wrong field: %+v", g)
	}
}

func TestPassHatK(t *testing.T) {
	s := &armStats{tasks: map[string][]bool{
		"a": {true, true, true, true, true},
		"b": {true, true, true, true, false},
		"c": {true},
	}}
	if got := s.passHatK(5); got != 0.5 {
		t.Fatalf("pass^5: got %v", got) // c has too few runs; a is 1, b is 0
	}
	near := func(a, b float64) bool { return a-b < 1e-9 && b-a < 1e-9 }
	if got := s.passHatK(1); !near(got, 2.8/3) {
		t.Fatalf("pass^1: got %v", got)
	}
	if got := s.passAt1(); !near(got, 2.8/3) {
		t.Fatalf("pass@1: got %v", got)
	}
}

// TestTruth builds a small repository, mirrors it bare as the lake does, and checks each
// family's truth against answers worked out by hand.
func TestTruth(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	ctx := context.Background()
	work := t.TempDir()
	repo := filepath.Join(work, "repo")
	git := func(env []string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		cmd.Env = append(cmd.Env, env...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(path, body string) {
		t.Helper()
		p := filepath.Join(repo, path)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	day := 0
	commit := func(who, msg string, paths ...string) string {
		t.Helper()
		day++
		date := "2025-01-" + twoDigits(day) + "T12:00:00Z"
		name, mail, _ := strings.Cut(who, "|")
		env := []string{
			"GIT_AUTHOR_NAME=" + name, "GIT_AUTHOR_EMAIL=" + mail, "GIT_AUTHOR_DATE=" + date,
			"GIT_COMMITTER_NAME=c", "GIT_COMMITTER_EMAIL=c@x", "GIT_COMMITTER_DATE=" + date,
		}
		git(nil, append([]string{"add", "--"}, paths...)...)
		git(env, "commit", "-q", "-m", msg)
		return git(nil, "rev-parse", "HEAD")
	}
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	git(nil, "init", "-q")

	ada, adaOld, bob := "Ada|ada@new.example", "ada l|ada@old.example", "Bob|bob@example"
	write(".mailmap", "Ada <ada@new.example> <ada@old.example>\n")
	write("a.go", "one\n")
	write("b.go", "x\n")
	commit(bob, "start", ".mailmap", "a.go", "b.go") // 01
	write("a.go", "one\ntwo\n")
	write("b.go", "y\n")
	commit(adaOld, "two", "a.go", "b.go") // 02
	write("a.go", "one\ntwo\nthree marker\n")
	write("c.go", "c\n")
	added := commit(ada, "three", "a.go", "c.go") // 03
	write("a.go", "one\ntwo\nthree marker\nfour\n")
	write("b.go", "z\n")
	fix := commit(bob, "net: fix CVE-2025-0001 in parsing", "a.go", "b.go") // 04
	write("c.go", "cc\n")
	commit(bob, "c", "c.go") // 05
	write("c.go", "ccc\n")
	pin := commit(bob, "c again", "c.go") // 06

	lake := filepath.Join(work, "lake")
	id := "repo-id"
	if out, err := exec.CommandContext(ctx, "git", "clone", "-q", "--bare", repo, filepath.Join(lake, "git", id+".git")).CombinedOutput(); err != nil {
		t.Fatalf("mirror: %v: %s", err, out)
	}
	base := Task{RepoID: id, Commit: pin}
	at := func(f func(*Task)) Task { t := base; f(&t); return t }
	cases := []struct {
		name string
		task Task
		want []string
	}{
		// a.go: Ada has two commits (one under her old address, which .mailmap joins), Bob two.
		{"commits, a tie joined by the mailmap", at(func(t *Task) { t.Family, t.Kind, t.Path = Ownership, ByCommits, "a.go" }),
			[]string{"ada", "ada l", "ada@new.example", "ada@old.example", "bob", "bob@example"}},
		// c.go at the pin is one line, Bob's.
		{"lines", at(func(t *Task) { t.Family, t.Kind, t.Path = Ownership, ByLines, "c.go" }),
			[]string{"bob", "bob@example"}},
		// b.go changes in 01, 02, 04 next to a.go each time; .mailmap only in 01.
		{"blast radius", at(func(t *Task) { t.Family, t.Path = BlastRadius, "b.go" }), []string{"a.go"}},
		{"regression", at(func(t *Task) { t.Family, t.Path, t.Text = Regression, "a.go", "three marker" }), []string{added}},
		{"security fix", at(func(t *Task) { t.Family, t.Text = SecurityFix, "cve-2025-0001" }), []string{fix}},
		// Days 03 to 06: c.go in three commits, a.go in two, b.go in one.
		{"hot spot", at(func(t *Task) {
			t.Family, t.Since, t.Until = HotSpot, "2025-01-03T00:00:00Z", "2025-01-06T23:00:00Z"
		}), []string{"c.go"}},
	}
	for _, c := range cases {
		tr, err := TruthOf(ctx, lake, c.task)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if strings.Join(tr.Accept, "|") != strings.Join(c.want, "|") {
			t.Errorf("%s: got %q, want %q", c.name, tr.Accept, c.want)
		}
	}
	if _, err := TruthOf(ctx, lake, at(func(t *Task) { t.Family, t.Text = SecurityFix, "CVE-1999-0000" })); !errors.Is(err, ErrNoTruth) {
		t.Errorf("an unknown CVE: got %v", err)
	}
}

func twoDigits(n int) string { return string(rune('0'+n/10)) + string(rune('0'+n%10)) }

package sandbox

import (
	"flag"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "write the golden files")

// golden is a policy with one of everything a profile has a rule for. No path exists, so
// the text is the same on every machine.
func golden() Policy {
	return Policy{
		Version: PolicyVersion,
		Read: []string{"/nowhere/sys", "/nowhere/w/repo/.git/config",
			`/nowhere/odd "q" (x) [y]` + "\n(allow default)"},
		Write:  []string{"/nowhere/w", "/nowhere/tmp"},
		Hide:   []string{"/nowhere/w/repo/secret"},
		Sealed: []string{"/nowhere/w/repo/.git/config.worktree"},

		GatePort: 3128, LocalPorts: []uint16{5173}, Sockets: []string{"/nowhere/agent.sock"},
	}
}

// TestSeatbeltProfile holds the profile of a policy to testdata, on every system, and
// proves that no path is ever part of its text.
func TestSeatbeltProfile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the paths of a macOS profile are not Windows paths")
	}
	text, params := seatbeltProfile(golden(), []string{"/nowhere/bin/tool"})
	got := text + "\n;; parameters\n;; " + strings.ReplaceAll(strings.Join(params, "\x00"), "\n", `\n`) + "\n"
	got = strings.ReplaceAll(got, "\x00", "\n;; ")
	if *update {
		if err := os.WriteFile("testdata/seatbelt.sb", []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile("testdata/seatbelt.sb")
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("profile changed (go test -run SeatbeltProfile -update writes it):\n%s", got)
	}
	if strings.Contains(text, "nowhere") {
		t.Error("a path is part of the profile's text")
	}
	for _, p := range []string{
		"ABOVE0=/nowhere/w", "ABOVE1=/nowhere/w/repo", "ABOVE2=/nowhere/w/repo/.git",
	} {
		if !slices.Contains(params, p) {
			t.Errorf("no %s: a folder above a read only one can be moved", p)
		}
	}
	// With nothing named there is no way out at all.
	if text, _ := seatbeltProfile(Policy{Write: []string{"/nowhere/w"}}, nil); strings.Contains(text, "network") {
		t.Errorf("a network rule without a port or a socket:\n%s", text)
	}
}

//go:build unix

package git

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/git/gittest"
)

// TestChildOpenFilesLimit: a git child gets a usable open-files limit although the gateway
// started with a soft limit of 256 (what systemd gives a service whose hard limit is high).
// Before, Go gave the child the soft limit it found and a fetch hit "Too many open files"
// while the gateway held 16 (#1226). The test runs itself under `ulimit -S -n 256`.
func TestChildOpenFilesLimit(t *testing.T) {
	gittest.RequireGit(t)
	if os.Getenv("AHTO_TEST_NOFILE_CHILD") == "1" {
		r := fileRunner(t)
		out, err := r.Run(t.Context(), "", nil, "-c", "alias.lim=!ulimit -S -n", "lim")
		if err != nil {
			t.Fatal(err)
		}
		os.Stdout.WriteString("LIMIT=" + strings.TrimSpace(string(out)) + "\n") //nolint:errcheck // the parent reads it
		return
	}
	cmd := exec.CommandContext(t.Context(), "sh", "-c", `ulimit -S -n 256 && exec "$0" -test.run '^TestChildOpenFilesLimit$' -test.v`, os.Args[0])
	cmd.Env = append(os.Environ(), "AHTO_TEST_NOFILE_CHILD=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	_, after, ok := strings.Cut(string(out), "LIMIT=")
	if !ok {
		t.Fatalf("no limit in the output:\n%s", out)
	}
	n, err := strconv.Atoi(strings.Fields(after)[0])
	if err != nil {
		t.Fatalf("limit %q: %v", after, err)
	}
	if n < 4096 {
		t.Fatalf("git child soft open-files limit = %d, want at least 4096", n)
	}
}

// TestFetchLeavesNoDescriptors: a fetch into a mirror closes every file it opened in the
// gateway: the count of open descriptors is the same before and after (#1226).
func TestFetchLeavesNoDescriptors(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "a.txt", "a\n", "one")
	r := fileRunner(t)
	dir := mirror(t, r, SHA1)
	open := func() int {
		ents, err := os.ReadDir("/dev/fd")
		if err != nil {
			t.Skip("no /dev/fd")
		}
		return len(ents)
	}
	if err := r.Fetch(t.Context(), dir, src, headSpecs, 0); err != nil { // warms the lazily opened ones
		t.Fatal(err)
	}
	before := open()
	for i := range 5 {
		gittest.Commit(t, src, "a.txt", strings.Repeat("x", i+2)+"\n", "next")
		if err := r.Fetch(t.Context(), dir, src, headSpecs, 0); err != nil {
			t.Fatal(err)
		}
	}
	if after := open(); after > before {
		t.Fatalf("open descriptors %d before five fetches, %d after", before, after)
	}
}

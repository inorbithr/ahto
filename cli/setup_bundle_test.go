package cli

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/bundle/bundletest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/perf"
)

// bundleSetup is a setup over a published demo bundle with the offer switched on. asked
// records each question with what setup had printed by then.
type bundleSetup struct {
	*agentSetup
	out    *strings.Builder
	b      *bundletest.Bundle
	dest   string
	asked  []string
	before []string
	answer bool
}

func newBundleSetup(t *testing.T, onPath ...string) *bundleSetup {
	t.Helper()
	t.Setenv(envBundleKeys, "")
	s, _, _ := fakeSetup(t, onPath...)
	bs := &bundleSetup{agentSetup: s, b: bundletest.Publish(t, bundlePrefix), dest: filepath.Join(t.TempDir(), "bundles", bundlePrefix)}
	bs.out = &strings.Builder{}
	s.out = bs.out
	s.bundle = &bundleOffer{
		interactive: true, base: bs.b.URL, keys: []string{p2p.FormatCA(bs.b.Public)}, dir: bs.dest,
		ask: func(q string) bool {
			bs.asked = append(bs.asked, q)
			bs.before = append(bs.before, bs.out.String())
			return bs.answer
		},
	}
	return bs
}

func (bs *bundleSetup) noLake(t *testing.T) {
	t.Helper()
	if _, err := os.Lstat(bs.dest); err == nil {
		t.Fatalf("a lake was installed at %s", bs.dest)
	}
	if ents, _ := os.ReadDir(filepath.Dir(bs.dest)); len(ents) > 1 { // the empty lock file may stay
		t.Fatalf("setup left files beside the lake: %v", ents)
	}
}

func TestSetupBundleNeverDownloadsWithoutAskingOnAnUnattendedRun(t *testing.T) {
	bs := newBundleSetup(t)
	bs.bundle.interactive = false // no terminal, no --bundle
	if err := bs.setup(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if len(bs.asked) != 0 || bs.b.Gets() != 0 {
		t.Errorf("asked %d times and made %d requests with no one to ask", len(bs.asked), bs.b.Gets())
	}
	bs.noLake(t)
	if !strings.Contains(bs.out.String(), "no terminal to ask on") || !strings.Contains(bs.out.String(), "ahto bundle fetch") {
		t.Errorf("setup said:\n%s", bs.out)
	}
}

func TestSetupBundleAnsweredNoDownloadsNothing(t *testing.T) {
	bs := newBundleSetup(t)
	bs.answer = false
	if err := bs.setup(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if len(bs.asked) != 1 {
		t.Fatalf("asked %d times, want once", len(bs.asked))
	}
	bs.noLake(t)
	if !strings.Contains(bs.out.String(), "skipped") {
		t.Errorf("setup said:\n%s", bs.out)
	}
	// Only latest.json and the manifest with its signature were read: no object was fetched.
	if n := bs.b.Gets(); n != 3 {
		t.Errorf("made %d requests, want 3 (latest.json, manifest.json, manifest.sig)", n)
	}
}

func TestSetupBundleShowsTheManifestSizeThenInstallsOnYes(t *testing.T) {
	bs := newBundleSetup(t)
	bs.answer = true
	if err := bs.setup(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	m := bs.b.Manifest
	size := perf.ByteSize(uint64(m.BytesTotal))
	if len(bs.asked) != 1 || !strings.Contains(bs.before[0], size) || !strings.Contains(bs.before[0], strconv.FormatInt(m.BytesTotal, 10)+" bytes") || !strings.Contains(bs.before[0], strconv.Itoa(len(m.Files))+" files") {
		t.Fatalf("before the question setup said %q, want the manifest's %s and %d bytes", bs.before, size, m.BytesTotal)
	}
	var st lake.Settings
	st.SetDefaults()
	st.Dir = bs.dest
	l, err := lake.Open(t.Context(), st, lake.Read)
	if err != nil {
		t.Fatalf("the installed lake does not open: %v", err)
	}
	defer func() { _ = l.Close() }()
	if c := l.Verify(); len(c.Problems) != 0 || c.Files == 0 {
		t.Errorf("installed lake check = %+v", c)
	}
	if !strings.Contains(bs.out.String(), "installed demo") {
		t.Errorf("setup said:\n%s", bs.out)
	}
}

func TestSetupBundleFlagDownloadsWithoutATerminal(t *testing.T) {
	bs := newBundleSetup(t)
	bs.bundle.interactive, bs.bundle.yes = false, true
	if err := bs.setup(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if len(bs.asked) != 0 {
		t.Error("--bundle asked a question")
	}
	if _, err := os.Stat(filepath.Join(bs.dest, "LAKE")); err != nil {
		t.Errorf("--bundle installed no lake: %v", err)
	}
}

// A refused signature leaves no lake, says so, and does not undo or skip the agent setup.
func TestSetupBundleSignatureFailureKeepsTheRestOfSetup(t *testing.T) {
	bs := newBundleSetup(t, "claude")
	bs.bundle.keys = []string{p2p.FormatCA(bs.b.Other)} // not the key that signed it
	bs.answer = true
	err := bs.setup(t.Context(), nil)
	if err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("error = %v, want the signature refusal", err)
	}
	bs.noLake(t)
	if len(bs.asked) != 0 {
		t.Error("asked to download a bundle that did not verify")
	}
	out := bs.out.String()
	if !strings.Contains(out, "claude: added the MCP server ahto") || !strings.Contains(out, "crawl bundle: not downloaded:") {
		t.Errorf("setup said:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(bs.home, ".claude", "skills", "ahto-mcp")); err != nil {
		t.Errorf("the skill was not installed: %v", err)
	}
}

// With no trusted key the offer would end in a refusal, so setup skips it and says how to
// pass one; asked for outright with --bundle, it is an error.
func TestSetupBundleWithoutAKeySaysHowToPassOne(t *testing.T) {
	bs := newBundleSetup(t)
	bs.bundle.keys = nil
	if err := bs.setup(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if len(bs.asked) != 0 || bs.b.Gets() != 0 {
		t.Error("offered a download it could not verify")
	}
	if !strings.Contains(bs.out.String(), "--bundle-key") || !strings.Contains(bs.out.String(), envBundleKeys) {
		t.Errorf("setup said:\n%s", bs.out)
	}
	bs.bundle.yes = true
	if err := bs.setup(t.Context(), nil); err == nil || !strings.Contains(err.Error(), envBundleKeys) {
		t.Errorf("--bundle with no key: error = %v", err)
	}
	bs.noLake(t)
}

func TestSetupBundleDryRunReadsAndWritesNothing(t *testing.T) {
	bs := newBundleSetup(t)
	bs.dry, bs.bundle.yes = true, true
	if err := bs.setup(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if bs.b.Gets() != 0 || len(bs.asked) != 0 {
		t.Error("a dry run reached the bundle server or asked")
	}
	bs.noLake(t)
	if !strings.Contains(bs.out.String(), "would download") {
		t.Errorf("setup said:\n%s", bs.out)
	}
}

func TestSetupBundleMalformedKeyIsAnErrorNotASkip(t *testing.T) {
	bs := newBundleSetup(t, "claude")
	bs.bundle.keys = []string{"ed25519:not-a-key"}
	err := bs.setup(t.Context(), nil)
	if err == nil {
		t.Fatalf("a malformed key was skipped, setup said:\n%s", bs.out)
	}
	if len(bs.asked) != 0 || bs.b.Gets() != 0 {
		t.Errorf("asked %d times, %d requests, with a key that does not parse", len(bs.asked), bs.b.Gets())
	}
	if !strings.Contains(bs.out.String(), "crawl bundle: not downloaded") {
		t.Errorf("setup did not report the key error:\n%s", bs.out)
	}
	bs.noLake(t)
}

func TestSetupBundleInstallsWhatWasShownEvenIfLatestMoves(t *testing.T) {
	bs := newBundleSetup(t)
	ask := bs.bundle.ask
	bs.bundle.ask = func(q string) bool {
		bs.b.Move() // the publisher publishes while the question is open
		return ask(q)
	}
	bs.answer = true
	err := bs.setup(t.Context(), nil)
	if err == nil || !strings.Contains(err.Error(), "moved") {
		t.Fatalf("error = %v, want a refusal that latest moved", err)
	}
	bs.noLake(t)
}

func TestSetupBundleStripsControlCharactersFromTheName(t *testing.T) {
	if got := noControl("de\x1b[2Jmo\r\n"); got != "de[2Jmo" {
		t.Fatalf("noControl = %q", got)
	}
}

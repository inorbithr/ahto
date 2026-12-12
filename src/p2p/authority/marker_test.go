package authority

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/raft"

	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/testwait"
)

// logTo makes the default logger, which a group's marker logs to, write into a buffer for
// the test.
func logTo(t *testing.T) *bytes.Buffer {
	var b bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&b, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &b
}

func wantLogged(t *testing.T, b *bytes.Buffer, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(b.String(), p) {
			t.Fatalf("log %q, want %q", b.String(), p)
		}
	}
	b.Reset()
}

// A stored snapshot leaves a marker for the log it holds, which only this node, under its
// own secret and the verifier version it runs, reads back. Anything else is ignored with a
// logged reason and the restart checks every signature; an entry appended after the
// marker, and a snapshot installed later, are always checked.
func TestMarker(t *testing.T) {
	logs := logTo(t)
	fr, id := frames(t, p2p.Draft{Kind: p2p.KindPerson, F: [][]byte{[]byte("bo"), []byte("person")}})
	last := fr[len(fr)-1]
	fr = fr[:len(fr)-1]
	dir := t.TempDir()
	want := p2p.NewLogV2("acme", nil)
	g := openGroup(t, dir, want)
	wantLogged(t, logs, "verified marker ignored", "none stored")
	for _, f := range fr {
		if err := g.Apply(f, time.Second).Error(); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.Snapshot().Error(); err != nil {
		t.Fatal(err)
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}

	root := openRoot(t, dir)
	if fi, err := root.Stat(secretFile); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the secret: %v, %v, want mode 0600", fi, err)
	}
	mark := func() *marker { return newMarker(root, "acme", "a", slog.New(slog.NewTextHandler(logs, nil))) }
	tr, err := mark().read()
	if err != nil || tr.N != want.Len() || tr.Head != want.Head() {
		t.Fatalf("marker %+v, %v, want %d entries at the log's head", tr, err, want.Len())
	}
	good, err := root.ReadFile(markerFile)
	if err != nil {
		t.Fatal(err)
	}
	put := func(name string, b []byte) {
		t.Helper()
		if err := root.WriteFile(name, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Each reason is logged by trust, and the marker is then not used.
	other := mark()
	other.version--
	other.write(*tr)
	if mark().trust() != nil {
		t.Fatal("a marker of an older verifier version holds")
	}
	wantLogged(t, logs, fmt.Sprintf("verifier version %d, this node runs %d", p2p.VerifyVersion-1, p2p.VerifyVersion))
	// The version is under the MAC: an old marker relabelled as this version fails it.
	relabelled, err := root.ReadFile(markerFile)
	if err != nil {
		t.Fatal(err)
	}
	binary.BigEndian.PutUint32(relabelled, p2p.VerifyVersion)
	put(markerFile, relabelled)
	if mark().trust() != nil {
		t.Fatal("an old version's marker relabelled as this version holds")
	}
	wantLogged(t, logs, "MAC fails")
	put(markerFile, good)
	for _, m := range []*marker{newMarker(root, "acme", "b", slog.Default()), newMarker(root, "beta", "a", slog.Default())} {
		if _, err := m.read(); err == nil || !strings.Contains(err.Error(), "MAC fails") {
			t.Fatalf("a marker read under another node id or network: %v", err)
		}
	}
	for i := range markerSize {
		bad := bytes.Clone(good)
		bad[i] ^= 1
		put(markerFile, bad)
		if mark().trust() != nil {
			t.Fatalf("a marker with byte %d changed holds", i)
		}
	}
	wantLogged(t, logs, "MAC fails")
	put(markerFile, good[:10])
	if mark().trust() != nil {
		t.Fatal("a short marker holds")
	}
	wantLogged(t, logs, "10 bytes, want 76")

	// A marker copied from another node fails under that node's secret.
	away := t.TempDir()
	aroot := openRoot(t, away)
	newMarker(aroot, "acme", "a", slog.Default())
	if err := aroot.WriteFile(markerFile, good, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newMarker(aroot, "acme", "a", slog.Default()).read(); err == nil {
		t.Fatal("a marker copied from another node holds")
	}
	put(markerFile, good)

	// A restart on the marker skips the checks of the entries it covers.
	got := p2p.NewLogV2("acme", nil)
	g = openGroup(t, dir, got)
	if err := g.Barrier(time.Second).Error(); err != nil {
		t.Fatal(err)
	}
	sameLog(t, got, want)
	if got.Trusted() != int(want.Len()) {
		t.Fatalf("a restart on the marker checked %d of %d entries again", int(want.Len())-got.Trusted(), want.Len())
	}
	wantLogged(t, logs, "verified marker used", "skipped="+strconv.FormatUint(want.Len(), 10))
	if !reads(got, id) {
		t.Fatal("after a restart on the marker the granted node is denied")
	}

	// An entry after the marker is checked: a forged one is refused, the real one applies.
	// raft fills Response only once Error has returned.
	apply := func(b []byte) any {
		t.Helper()
		f := g.Apply(b, time.Second)
		if err := f.Error(); err != nil {
			t.Fatal(err)
		}
		return f.Response()
	}
	forged := bytes.Clone(last)
	forged[len(forged)-1] ^= 1
	if resp := apply(forged); resp == nil {
		t.Fatal("a forged entry appended after the marker was accepted")
	}
	if resp := apply(last); resp != nil {
		t.Fatalf("the real entry after the marker: %v", resp)
	}
	// A snapshot installed after the start, as from the leader, takes no trust.
	if err := got.Restore(want.Encode()); err != nil || got.Trusted() != 0 {
		t.Fatalf("a later install: err %v, %d entries taken on trust, want none", err, got.Trusted())
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}

	// A marker of an older verifier version: the start checks everything, and the next
	// snapshot writes a marker of this version.
	other.write(*tr)
	got = p2p.NewLogV2("acme", nil)
	g = openGroup(t, dir, got)
	if got.Trusted() != 0 {
		t.Fatalf("a start on an old version's marker took %d entries on trust", got.Trusted())
	}
	wantLogged(t, logs, "verified marker ignored", fmt.Sprintf("verifier version %d", p2p.VerifyVersion-1))
	apply(forged) // refused, but raft's index moves, so there is something new to snapshot
	if err := g.Snapshot().Error(); err != nil {
		t.Fatal(err)
	}
	held := got.Encode()
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
	if tr, err := mark().read(); err != nil || tr.N != got.Len() {
		t.Fatalf("after a full check: marker %+v, %v, want one for %d entries", tr, err, got.Len())
	}

	// Each snapshot's last entry is inside the marked part; its signature's last byte is the
	// file's. The full check that follows finds it in each, so raft has none to fall back to.
	for _, id := range snapshots(t, dir) {
		snap := filepath.Join(dir, "snapshots", id)
		b, err := os.ReadFile(snap)
		if err != nil {
			t.Fatal(err)
		}
		b[len(b)-1] ^= 1
		if err := os.WriteFile(snap, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	conf := raft.DefaultConfig()
	conf.LocalID, conf.LogOutput = "a", io.Discard
	_, trans := raft.NewInmemTransport("a")
	if g, err := Open(dir, conf, trans, nil, p2p.NewLogV2("acme", nil)); err == nil {
		_ = g.Close()
		t.Fatal("a snapshot changed inside the marked part opened")
	}

	// A group with this node's secret and marker but no snapshot: the trust is dropped once
	// the start is done, and the same log installed later, as from the leader, is checked in
	// full.
	fresh := t.TempDir()
	froot := openRoot(t, fresh)
	for _, name := range []string{secretFile, markerFile} {
		b, err := root.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := froot.WriteFile(name, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	logs.Reset()
	got = p2p.NewLogV2("acme", nil)
	g = openGroup(t, fresh, got)
	wantLogged(t, logs, "verified marker ignored", "does not hold the marked log")
	if err := got.Restore(held); err != nil || got.Trusted() != 0 {
		t.Fatalf("an install after a start without a snapshot: err %v, %d entries taken on trust, want none", err, got.Trusted())
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
}

// A secret that is not one is replaced, which voids every marker under the old one; a
// group dir that cannot keep a secret gives no marker, logged, and a full check.
func TestMarkerSecret(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	dir := t.TempDir()
	root := openRoot(t, dir)
	m := newMarker(root, "acme", "a", log)
	m.write(p2p.Trust{N: 3})
	if err := root.WriteFile(secretFile, []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newMarker(root, "acme", "a", log).read(); err == nil {
		t.Fatal("a marker holds under a replaced secret")
	}
	if key, err := root.ReadFile(secretFile); err != nil || len(key) != secretSize {
		t.Fatalf("the secret was not replaced: %d bytes, %v", len(key), err)
	}

	// A directory where the key belongs: no key can be written there, also as root, which
	// a read-only folder does not stop (CI runs as root).
	ro := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ro, secretFile, "taken"), 0o700); err != nil {
		t.Fatal(err)
	}
	if newMarker(openRoot(t, ro), "acme", "a", log) != nil {
		t.Fatal("a marker without a kept secret")
	}
	wantLogged(t, &logs, "verified marker off")
	var none *marker
	none.write(p2p.Trust{N: 1})
	none.started(&p2p.Trust{N: 1}, 1, 0)
	if none.trust() != nil {
		t.Fatal("a nil marker trusts")
	}
}

func snapshots(t *testing.T, dir string) []string {
	t.Helper()
	snaps, err := OpenSnapshots(openRoot(t, filepath.Join(dir, "snapshots")))
	if err != nil {
		t.Fatal(err)
	}
	list, err := snaps.List()
	if err != nil || len(list) == 0 {
		t.Fatalf("%d snapshots, %v", len(list), err)
	}
	ids := make([]string, len(list))
	for i, m := range list {
		ids[i] = m.ID
	}
	return ids
}

// A snapshot leaves a state checkpoint beside the marker. A restart on both starts from it
// and applies none of the entries it covers; a checkpoint that is changed, cut, from another
// secret or of another verifier version is ignored, logged, and every entry is applied, to
// the same log and the same answers.
func TestCheckpointRestart(t *testing.T) {
	logs := logTo(t)
	fr, id := frames(t)
	dir := t.TempDir()
	want := p2p.NewLogV2("acme", nil)
	g := openGroup(t, dir, want)
	for _, f := range fr {
		if err := g.Apply(f, time.Second).Error(); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.Snapshot().Error(); err != nil {
		t.Fatal(err)
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
	root := openRoot(t, dir)
	good, err := root.ReadFile(checkpointFile)
	if err != nil {
		t.Fatalf("a snapshot left no checkpoint: %v", err)
	}
	put := func(b []byte) {
		t.Helper()
		if err := root.WriteFile(checkpointFile, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	start := func() (*p2p.LogV2, int) {
		t.Helper()
		logs.Reset()
		got := p2p.NewLogV2("acme", nil)
		g := openGroup(t, dir, got)
		if err := g.Barrier(time.Second).Error(); err != nil {
			t.Fatal(err)
		}
		n := got.Started()
		sameLog(t, got, want)
		if !reads(got, id) {
			t.Fatal("after the start the granted node is denied")
		}
		if err := g.Close(); err != nil {
			t.Fatal(err)
		}
		return got, n
	}

	if _, n := start(); n != int(want.Len()) {
		t.Fatalf("a restart on the checkpoint took %d of %d entries from it", n, want.Len())
	}
	wantLogged(t, logs, "verified marker used", "from_checkpoint="+strconv.FormatUint(want.Len(), 10))

	flip := func(i int) []byte { b := bytes.Clone(good); b[i] ^= 1; return b }
	for name, bad := range map[string][]byte{
		"version":   flip(0),
		"mac":       flip(5),
		"body":      flip(len(good) - 1),
		"cut":       good[:len(good)-7],
		"short":     good[:10],
		"empty":     nil,
		"appended":  append(bytes.Clone(good), 0),
		"zero-body": good[:4+32],
	} {
		put(bad)
		if _, n := start(); n != 0 {
			t.Fatalf("%s: a bad checkpoint took %d entries from it", name, n)
		}
		wantLogged(t, logs, "state checkpoint ignored")
	}

	// Another node's checkpoint fails under this node's secret; a restart without the
	// checkpoint file applies every entry and says nothing about one.
	if err := os.Remove(filepath.Join(dir, checkpointFile)); err != nil {
		t.Fatal(err)
	}
	if _, n := start(); n != 0 {
		t.Fatalf("no checkpoint: %d entries taken from it", n)
	}
}

// A node with no marker, and none of its own checkpoint, starts from the state a CA-signed
// KindCheckpoint entry committed to: the log is the same as a full replay's, and a signed
// file that is changed or cut costs only applying the entries.
func TestSignedCheckpointRestart(t *testing.T) {
	logs := logTo(t)
	src, ca, cp := signedSource(t)
	caKey, _ := p2p.KeyV2(ca)

	dir := t.TempDir()
	g := openGroup(t, dir, p2p.NewLogV2("acme", caKey))
	for _, f := range src.Since(0) {
		if err := g.Apply(f, time.Second).Error(); err != nil {
			t.Fatal(err)
		}
	}
	// The snapshot is taken with no signed file, so it carries none: the file's own fallback
	// is what the restarts below test. TestSnapshotCarriesSignedCheckpoint covers the carry.
	good, err := os.ReadFile(filepath.Join(dir, signedFile))
	if err != nil {
		t.Fatalf("a signed checkpoint entry left no file: %v", err)
	}
	if err := os.Remove(filepath.Join(dir, signedFile)); err != nil {
		t.Fatal(err)
	}
	if err := g.Snapshot().Error(); err != nil {
		t.Fatal(err)
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
	root := openRoot(t, dir)
	if err := root.WriteFile(signedFile, good, 0o600); err != nil {
		t.Fatal(err)
	}
	// This node has no marker and no checkpoint of its own.
	for _, f := range []string{markerFile, checkpointFile} {
		if err := root.Remove(f); err != nil {
			t.Fatal(err)
		}
	}
	start := func() int {
		t.Helper()
		logs.Reset()
		got := p2p.NewLogV2("acme", caKey)
		g := openGroup(t, dir, got)
		if err := g.Barrier(time.Second).Error(); err != nil {
			t.Fatal(err)
		}
		n := got.Started()
		sameLog(t, got, src)
		if err := g.Close(); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := start(); n != int(cp.N) {
		t.Fatalf("a restart took %d entries from the signed checkpoint, want %d", n, cp.N)
	}
	for name, bad := range map[string][]byte{
		"body": func() []byte { b := bytes.Clone(good); b[len(b)-1] ^= 1; return b }(),
		"cut":  good[:len(good)-7],
	} {
		if err := root.WriteFile(signedFile, bad, 0o600); err != nil {
			t.Fatal(err)
		}
		if n := start(); n != 0 {
			t.Fatalf("%s: a bad signed checkpoint took %d entries", name, n)
		}
	}
}

// signedSource is a log of a CA with a signed checkpoint entry in it, and that entry's state.
func signedSource(t *testing.T) (src *p2p.LogV2, ca ed25519.PrivateKey, cp p2p.Checkpoint) {
	t.Helper()
	_, ca, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	src = founded(t, ca, guardianKeys, 3)
	add := func(d p2p.Draft) {
		t.Helper()
		if _, err := src.Add(ca, d); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{"ana", "bob", "cy"} {
		add(p2p.Draft{Kind: p2p.KindPerson, F: [][]byte{[]byte(p), []byte("person")}})
	}
	d, cp := src.CheckpointDraft()
	add(d)
	add(p2p.Draft{Kind: p2p.KindPerson, F: [][]byte{[]byte("dee"), []byte("person")}})
	return src, ca, cp
}

// A leader that holds the CA key issues a signed checkpoint once enough entries passed since
// the last, and then waits for that many again.
func TestCheckpointSchedule(t *testing.T) {
	_, ca, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caKey, _ := p2p.KeyV2(ca)
	src := founded(t, ca, guardianKeys, 3)
	dir := t.TempDir()
	log := p2p.NewLogV2("acme", caKey)
	g := openGroup(t, dir, log)
	defer func() { _ = g.Close() }()
	for _, f := range src.Since(0) {
		if err := g.Apply(f, time.Second).Error(); err != nil {
			t.Fatal(err)
		}
	}
	base := log.Len()
	g.Checkpoints(ca, base+2)
	add := func(name string) {
		t.Helper()
		if _, err := g.Add(ca, p2p.Draft{Kind: p2p.KindPerson, F: [][]byte{[]byte(name), []byte("person")}}, time.Second); err != nil {
			t.Fatal(err)
		}
	}
	add("ana")
	time.Sleep(300 * time.Millisecond) // many ticks of 50 ms
	if log.Len() != base+1 {
		t.Fatalf("a checkpoint came after %d entries, every %d", 1, 2)
	}
	add("bob")
	testwait.Eventually(t, "the checkpoint entry", func() bool { return log.Len() == base+3 })
	if log.CheckpointAge() != 0 {
		t.Fatalf("age %d after a checkpoint", log.CheckpointAge())
	}
	if _, err := openRoot(t, dir).ReadFile(signedFile); err != nil {
		t.Fatalf("the leader kept no signed checkpoint: %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	if log.Len() != base+3 {
		t.Fatalf("a second checkpoint with no entries since: %d entries", log.Len())
	}
	g.Checkpoints(nil, 0) // off
	add("cy")
	add("dee")
	time.Sleep(300 * time.Millisecond)
	if log.Len() != base+5 {
		t.Fatalf("a checkpoint with the schedule off: %d entries", log.Len())
	}
}

// The group commits a checkpoint the CA signed offline from a draft, with no CA key in the
// process, and refuses any other kind of entry and a draft another entry overtook.
func TestOfflineCheckpointCommit(t *testing.T) {
	_, ca, _ := ed25519.GenerateKey(rand.Reader)
	caKey, _ := p2p.KeyV2(ca)
	src := founded(t, ca, guardianKeys, 3)
	log := p2p.NewLogV2("acme", caKey)
	g := openGroup(t, t.TempDir(), log)
	defer func() { _ = g.Close() }()
	for _, f := range src.Since(0) {
		if err := g.Apply(f, time.Second).Error(); err != nil {
			t.Fatal(err)
		}
	}
	body, err := log.Unsigned(nil, p2p.Draft{Kind: p2p.KindCheckpoint})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := p2p.SignOffline("acme", ca, body)
	if err != nil {
		t.Fatal(err)
	}
	n := log.Len()
	if err := g.CommitSigned(raw, time.Second, p2p.KindCheckpoint); err != nil || log.Len() != n+1 {
		t.Fatalf("len %d, %v", log.Len(), err)
	}
	if err := g.CommitSigned(raw, time.Second, p2p.KindCheckpoint); err != nil && !errors.Is(err, p2p.ErrFork) {
		t.Fatalf("the same entry again: %v", err)
	}
	person, _ := log.Seal(ca, p2p.Draft{Kind: p2p.KindPerson, F: [][]byte{[]byte("ana"), []byte("person")}})
	if err := g.CommitSigned(person, time.Second, p2p.KindCheckpoint); !errors.Is(err, p2p.ErrBadEntry) {
		t.Fatalf("a person entry: %v", err)
	}
}

// A snapshot the leader sends carries the signed checkpoint: a follower that installs it has
// the same log, starts from the state, and keeps the body for its own restarts.
func TestSnapshotCarriesSignedCheckpoint(t *testing.T) {
	src, ca, cp := signedSource(t)
	caKey, _ := p2p.KeyV2(ca)
	leaderRoot := openRoot(t, t.TempDir())
	leader := FSM{Log: p2p.NewLogV2("acme", caKey), root: leaderRoot}
	leader.Log.OnSigned(func(c p2p.Checkpoint) { writeSigned(leaderRoot, c) })
	for _, f := range src.Since(0) {
		if r := leader.Apply(&raft.Log{Data: f}); r != nil {
			t.Fatal(r)
		}
	}
	snaps, err := OpenSnapshots(openRoot(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	snap, err := leader.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	sink, _ := snaps.Create(1, 4, 1, raft.Configuration{}, 0, nil)
	if err := snap.Persist(sink); err != nil {
		t.Fatal(err)
	}
	install := func(root *os.Root) *FSM {
		t.Helper()
		f := &FSM{Log: p2p.NewLogV2("acme", caKey), root: root}
		_, rc, err := snaps.Open(sinkID(t, snaps))
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Restore(rc); err != nil {
			t.Fatal(err)
		}
		sameLog(t, f.Log, src)
		return f
	}
	followerRoot := openRoot(t, t.TempDir())
	f := install(followerRoot)
	if f.Log.Started() != int(cp.N) {
		t.Fatalf("the follower started at %d, want %d", f.Log.Started(), cp.N)
	}
	got, err := followerRoot.ReadFile(signedFile)
	if err != nil || !bytes.Equal(got, cp.Raw) {
		t.Fatalf("the follower kept %d bytes, %v", len(got), err)
	}
	// A node with no way to keep it still installs the same log.
	install(nil)
	// A snapshot with no trailer is the entries as before.
	b, sc := splitSigned(withSigned([]byte("entries"), &cp))
	if string(b) != "entries" || sc == nil || sc.N != cp.N {
		t.Fatalf("split: %q %v", b, sc)
	}
	if b, sc := splitSigned([]byte("entries")); string(b) != "entries" || sc != nil {
		t.Fatalf("a plain snapshot split into %q %v", b, sc)
	}
}

// A CA that leaked cannot run a guardian's open rekey out of time by dating an entry far
// ahead: every commit path refuses a time past now and the skew, so the log's clock never
// leaps over the request's expiry, and the guardians still sign it.
func TestFutureEntryCannotExpireGuardianRekey(t *testing.T) {
	_, ca, _ := ed25519.GenerateKey(rand.Reader)
	caKey, _ := p2p.KeyV2(ca)
	src := founded(t, ca, guardianKeys, 3)
	log := p2p.NewLogV2("acme", caKey)
	g := openGroup(t, t.TempDir(), log)
	defer func() { _ = g.Close() }()
	for _, f := range src.Since(0) {
		if err := g.Apply(f, time.Second).Error(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := g.Add(ca, p2p.Draft{Kind: p2p.KindMinReader, Arg: 4}, time.Second); err != nil {
		t.Fatal(err)
	}
	_, next, _ := ed25519.GenerateKey(rand.Reader)
	nk, _ := p2p.KeyV2(next)
	now := time.Now()
	if _, err := g.Add(guardians[0], p2p.Draft{Kind: p2p.KindRekey, Expires: uint64(now.Add(time.Hour).Unix()), F: [][]byte{nk}}, time.Second); err != nil {
		t.Fatalf("the guardian's open: %v", err)
	}
	future := uint64(now.Add(48 * time.Hour).Unix())
	// Unsigned stamps the time itself, so a holder of the CA key seals the entry by hand.
	d, _ := log.CheckpointDraft()
	d.Time = future
	raw, err := log.Seal(ca, d)
	if err != nil {
		t.Fatal(err)
	}
	n := log.Len()
	if err := g.CommitSigned(raw, time.Second, p2p.KindCheckpoint); !errors.Is(err, p2p.ErrBadEntry) || log.Len() != n {
		t.Fatalf("an offline entry dated two days ahead: %v, len %d want %d", err, log.Len(), n)
	}
	if _, err := g.Add(ca, p2p.Draft{Kind: p2p.KindCheckpoint, Time: future}, time.Second); !errors.Is(err, p2p.ErrBadEntry) {
		t.Fatalf("an online entry dated two days ahead: %v", err)
	}
	q, ok := log.Snapshot().Rekey(time.Now().Unix())
	if !ok {
		t.Fatal("the guardian's rekey expired")
	}
	if _, err := g.Add(guardians[1], p2p.Draft{Kind: p2p.KindQuorumSign, F: [][]byte{q.ID[:], guardians[1].Public().(ed25519.PublicKey), ed25519.Sign(guardians[1], q.Payload("acme"))}}, time.Second); err != nil {
		t.Fatalf("a guardian signs after the refused entries: %v", err)
	}
}

// While a request is open the leader that holds the CA key also checkpoints when the log has
// been quiet for TickEvery, so log time moves and the request expires (RFC 0050, Phase 2 step
// 1); with none open, or with the log busy, it does not. It is the checkpoint schedule's own
// loop, not a second ticker.
func TestCheckpointTickWhileRequestOpen(t *testing.T) {
	_, ca, _ := ed25519.GenerateKey(rand.Reader)
	caKey, _ := p2p.KeyV2(ca)
	src := founded(t, ca, guardianKeys, 3)
	log := p2p.NewLogV2("acme", caKey)
	g := openGroup(t, t.TempDir(), log)
	defer func() { _ = g.Close() }()
	for _, f := range src.Since(0) {
		if err := g.Apply(f, time.Second).Error(); err != nil {
			t.Fatal(err)
		}
	}
	quiet := time.Now().Add(TickEvery + time.Minute)
	if g.tickDue(quiet) {
		t.Fatal("a tick with no request open")
	}
	open := true
	g.OpenRequests(func() bool { return open })
	if g.tickDue(time.Now()) || !g.tickDue(quiet) {
		t.Fatal("a tick must wait for a quiet log while a request is open")
	}
	open = false
	if g.tickDue(quiet) {
		t.Fatal("a tick after the request closed")
	}
	// Through run: the count is far off, the log is not quiet, so nothing is written.
	open = true
	g.Checkpoints(ca, 1000)
	base := log.Len()
	time.Sleep(300 * time.Millisecond)
	if log.Len() != base {
		t.Fatalf("a busy log was ticked: %d entries, want %d", log.Len(), base)
	}
}

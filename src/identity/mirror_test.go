package identity

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"google.golang.org/protobuf/encoding/protojson"
)

// slowMirror keeps the mirror's loop from running during a test, so only Keep and Close
// copy.
func slowMirror(t *testing.T) {
	t.Helper()
	was := mirrorEvery
	mirrorEvery = time.Hour
	t.Cleanup(func() { mirrorEvery = was })
}

// mirrored is every event in dir's day files, in file order, and the files' names.
func mirrored(t *testing.T, dir string) ([]*identityv1.AuditEvent, []string) {
	t.Helper()
	names, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(names)
	var evs []*identityv1.AuditEvent
	base := make([]string, len(names))
	for i, n := range names {
		base[i] = filepath.Base(n)
		b, err := os.ReadFile(n)
		if err != nil {
			t.Fatal(err)
		}
		sc := bufio.NewScanner(bytes.NewReader(b))
		for sc.Scan() {
			ev := &identityv1.AuditEvent{}
			if err := protojson.Unmarshal(sc.Bytes(), ev); err != nil {
				t.Fatalf("%s: %v", filepath.Base(n), err)
			}
			evs = append(evs, ev)
		}
	}
	return evs, base
}

// everyEvent is every audit event the service has, oldest first, read without a call, so
// reading adds no sign-in.
func everyEvent(t *testing.T, f *fixture) []*identityv1.AuditEvent {
	t.Helper()
	net, node, rd, err := f.svc.rows(0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer rd.close()
	var evs []*identityv1.AuditEvent
	for r := range walk(net, node, false) {
		ev, err := rd.event(r)
		if err != nil {
			t.Fatal(err)
		}
		evs = append(evs, ev)
	}
	return evs
}

// The mirror copies every network and node event once, across restarts and days, with
// each scope in order, and keeps its place in mirror.pos.
func TestAuditMirror(t *testing.T) {
	slowMirror(t)
	f := newFixture(t)
	dir := t.TempDir()
	dev := f.person(t, "p1", RoleMember, "")
	f.session(t, dev)
	if err := f.svc.Keep(dir, 0); err != nil {
		t.Fatal(err)
	}
	f.person(t, "p2", RoleMember, "")
	f.session(t, dev)
	if err := f.svc.Close(); err != nil {
		t.Fatal(err)
	}

	f.boot(t)
	f.clock = f.clock.Add(24 * time.Hour)
	if err := f.svc.Keep(dir, 365*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	f.person(t, "p3", RoleMember, "")
	f.session(t, dev)
	if err := f.svc.Close(); err != nil {
		t.Fatal(err)
	}

	f.boot(t)
	want := everyEvent(t, f)
	got, files := mirrored(t, dir)
	if len(files) != 2 {
		t.Errorf("day files %v, want one for each of two days", files)
	}
	if len(got) != len(want) {
		t.Fatalf("%d events mirrored, want %d", len(got), len(want))
	}
	seen := map[string]bool{}
	last := map[identityv1.AuditEvent_Scope]uint64{}
	for _, ev := range got {
		h := hex.EncodeToString(ev.GetEntryHash())
		if seen[h] {
			t.Errorf("event %s %d mirrored twice", ev.GetAction(), ev.GetSeq())
		}
		seen[h] = true
		if s := ev.GetScope(); ev.GetSeq() <= last[s] && (s != identityv1.AuditEvent_SCOPE_NETWORK || ev.GetSeq() != 0) {
			t.Errorf("%v event %d after %d", s, ev.GetSeq(), last[s])
		} else {
			last[s] = ev.GetSeq()
		}
	}
	nodes := 0
	for _, ev := range want {
		if !seen[hex.EncodeToString(ev.GetEntryHash())] {
			t.Errorf("event %s %d not mirrored", ev.GetAction(), ev.GetSeq())
		}
		if ev.GetScope() == identityv1.AuditEvent_SCOPE_NODE {
			nodes++
		}
	}
	if nodes != 3 {
		t.Errorf("%d node events, want the three sign-ins", nodes)
	}
	if _, err := os.Stat(filepath.Join(dir, mirrorPos)); err != nil {
		t.Error(err)
	}
}

// Retention removes the journal's and the copy's day files once their whole day is past
// it, never the newest of either, and the copy holds nothing older. The log is kept.
func TestAuditRetention(t *testing.T) {
	slowMirror(t)
	f := newFixture(t)
	dev := f.person(t, "p1", RoleMember, "")
	if err := f.svc.Close(); err != nil {
		t.Fatal(err)
	}
	day := 24 * time.Hour
	writeJournal(t, filepath.Join(f.dir, journalDir), f.clock.Add(-10*day), 3, day)
	dir := t.TempDir()
	for _, d := range []time.Duration{-10 * day, -9 * day} {
		name := filepath.Join(dir, f.clock.Add(d).UTC().Format(time.DateOnly)+".jsonl")
		if err := os.WriteFile(name, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	entries := f.log.Len()

	f.boot(t)
	f.session(t, dev)
	if err := f.svc.Keep(dir, 2*day); err != nil {
		t.Fatal(err)
	}
	today := f.clock.UTC().Format(time.DateOnly)
	logs, err := f.svc.journal.days()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(logs, []string{today + ".log"}) {
		t.Errorf("journal files %v, want only today's", logs)
	}
	old := f.clock.Add(-9*day).UTC().Format(time.DateOnly) + ".jsonl"
	if _, files := mirrored(t, dir); !slices.Equal(files, []string{old, today + ".jsonl"}) {
		t.Errorf("copy files %v, want the newest old one kept and today's", files)
	}

	f.clock = f.clock.Add(day)
	if err := f.svc.keep(f.svc.mirror); err != nil {
		t.Fatal(err)
	}
	evs, files := mirrored(t, dir)
	if !slices.Equal(files, []string{today + ".jsonl"}) {
		t.Errorf("a day later the copy files are %v, want only today's", files)
	}
	cut := f.clock.Add(-2 * day)
	for _, ev := range evs {
		if ev.GetScope() == identityv1.AuditEvent_SCOPE_NODE && ev.GetTime().AsTime().Before(cut) {
			t.Errorf("a node event from %v, before retention", ev.GetTime().AsTime())
		}
	}
	if len(evs) == 0 || f.log.Len() != entries {
		t.Errorf("%d events copied; the log has %d entries, had %d", len(evs), f.log.Len(), entries)
	}
}

// A folder Keep cannot make fails the start.
func TestAuditMirrorBadDir(t *testing.T) {
	slowMirror(t)
	f := newFixture(t)
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Keep(filepath.Join(file, "audit"), 0); err == nil {
		t.Fatal("Keep took a folder under a file")
	}
	if f.svc.mirror != nil {
		t.Fatal("a failed Keep left a mirror")
	}
}

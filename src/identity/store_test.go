package identity

import (
	"crypto/sha256"
	"os"
	"testing"
	"time"
)

func testRoot(t *testing.T, dir string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

func testSession(person string, at time.Time) *session {
	s := &session{id: sha256.Sum256([]byte(person + at.String())), person: person, cred: []byte{1, 2}, client: "test", created: at.Unix()}
	s.used.Store(at.Unix())
	return s
}

// A session outlives the node: a store opened again on the same folder has it.
func TestStoreSurvivesRestart(t *testing.T) {
	dir, now := t.TempDir(), time.Unix(1_800_000_000, 0)
	st, err := openStore(testRoot(t, dir), now, personalIdle)
	if err != nil {
		t.Fatal(err)
	}
	s := testSession("p1", now)
	if err := st.add(s); err != nil {
		t.Fatal(err)
	}
	again, err := openStore(testRoot(t, dir), now.Add(time.Hour), personalIdle)
	if err != nil {
		t.Fatal(err)
	}
	got := again.get(s.id, now.Add(time.Hour), personalIdle)
	if got == nil || got.person != "p1" || string(got.cred) != string(s.cred) || got.client != "test" {
		t.Fatalf("after a restart: %+v", got)
	}
	if ok, err := again.end(s.id); !ok || err != nil {
		t.Fatalf("end: %v %v", ok, err)
	}
	third, err := openStore(testRoot(t, dir), now, personalIdle)
	if err != nil {
		t.Fatal(err)
	}
	if third.get(s.id, now, personalIdle) != nil {
		t.Fatal("an ended session came back after a restart")
	}
}

// Thirty idle days end a session; a day less does not, and use moves the limit.
func TestStoreIdleEnds(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, err := openStore(testRoot(t, t.TempDir()), now, personalIdle)
	if err != nil {
		t.Fatal(err)
	}
	s := testSession("p1", now)
	if err := st.add(s); err != nil {
		t.Fatal(err)
	}
	day := 24 * time.Hour
	if st.get(s.id, now.Add(29*day), personalIdle) == nil {
		t.Fatal("29 idle days ended the session")
	}
	// That use moved the last use to day 29, so day 58 is 29 idle days.
	if st.get(s.id, now.Add(58*day), personalIdle) == nil {
		t.Fatal("a used session ended")
	}
	if st.get(s.id, now.Add(88*day), personalIdle) != nil {
		t.Fatal("30 idle days did not end the session")
	}
	if len(st.of("")) != 0 {
		t.Fatal("the idle session is still listed")
	}
}

// Use is written at most once a day: calls within the day leave the file alone.
func TestStoreTouchOncePerDay(t *testing.T) {
	dir, now := t.TempDir(), time.Unix(1_800_000_000, 0)
	root := testRoot(t, dir)
	st, err := openStore(root, now, personalIdle)
	if err != nil {
		t.Fatal(err)
	}
	s := testSession("p1", now)
	if err := st.add(s); err != nil {
		t.Fatal(err)
	}
	before, err := root.ReadFile(sessionFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []time.Duration{time.Minute, time.Hour, 23 * time.Hour} {
		st.get(s.id, now.Add(d), personalIdle)
	}
	mid, _ := root.ReadFile(sessionFile)
	if string(mid) != string(before) || s.used.Load() != now.Unix() {
		t.Fatal("a use within the day was written")
	}
	st.get(s.id, now.Add(25*time.Hour), personalIdle)
	after, _ := root.ReadFile(sessionFile)
	if string(after) == string(before) || s.used.Load() != now.Add(25*time.Hour).Unix() {
		t.Fatal("a use after a day was not written")
	}
}

// A person's sessions are listed newest first.
func TestStoreOfNewestFirst(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, err := openStore(testRoot(t, t.TempDir()), now, personalIdle)
	if err != nil {
		t.Fatal(err)
	}
	a, b, c := testSession("p1", now), testSession("p1", now.Add(time.Minute)), testSession("p2", now)
	for _, s := range []*session{a, b, c} {
		if err := st.add(s); err != nil {
			t.Fatal(err)
		}
	}
	got := st.of("p1")
	if len(got) != 2 || got[0] != b || got[1] != a {
		t.Fatalf("of p1: %v", got)
	}
}

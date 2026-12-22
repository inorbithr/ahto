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

// personal is the session id names under the personal profile, nil for none.
func personal(st *store, id [32]byte, now time.Time) *session {
	s, _ := st.get(id, now, personalIdle, 0)
	return s
}

func testSession(person string, at time.Time) *session {
	s := &session{id: sha256.Sum256([]byte(person + at.String())), person: person, cred: []byte{1, 2}, client: "test", created: at.Unix()}
	s.used.Store(at.Unix())
	return s
}

// A session outlives the node: a store opened again on the same folder has it.
func TestStoreSurvivesRestart(t *testing.T) {
	dir, now := t.TempDir(), time.Unix(1_800_000_000, 0)
	st, err := openStore(testRoot(t, dir), now, personalIdle, 0)
	if err != nil {
		t.Fatal(err)
	}
	s := testSession("p1", now)
	if err := st.add(s); err != nil {
		t.Fatal(err)
	}
	again, err := openStore(testRoot(t, dir), now.Add(time.Hour), personalIdle, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := personal(again, s.id, now.Add(time.Hour))
	if got == nil || got.person != "p1" || string(got.cred) != string(s.cred) || got.client != "test" {
		t.Fatalf("after a restart: %+v", got)
	}
	if ok, err := again.end(s.id, endSignedOut); !ok || err != nil {
		t.Fatalf("end: %v %v", ok, err)
	}
	third, err := openStore(testRoot(t, dir), now, personalIdle, 0)
	if err != nil {
		t.Fatal(err)
	}
	if personal(third, s.id, now) != nil {
		t.Fatal("an ended session came back after a restart")
	}
}

// Thirty idle days end a session; a day less does not, and use moves the limit.
func TestStoreIdleEnds(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, err := openStore(testRoot(t, t.TempDir()), now, personalIdle, 0)
	if err != nil {
		t.Fatal(err)
	}
	s := testSession("p1", now)
	if err := st.add(s); err != nil {
		t.Fatal(err)
	}
	day := 24 * time.Hour
	if personal(st, s.id, now.Add(29*day)) == nil {
		t.Fatal("29 idle days ended the session")
	}
	// That use moved the last use to day 29, so day 58 is 29 idle days.
	if personal(st, s.id, now.Add(58*day)) == nil {
		t.Fatal("a used session ended")
	}
	if personal(st, s.id, now.Add(88*day)) != nil {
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
	st, err := openStore(root, now, personalIdle, 0)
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
		personal(st, s.id, now.Add(d))
	}
	mid, _ := root.ReadFile(sessionFile)
	if string(mid) != string(before) || s.used.Load() != now.Unix() {
		t.Fatal("a use within the day was written")
	}
	personal(st, s.id, now.Add(25*time.Hour))
	after, _ := root.ReadFile(sessionFile)
	if string(after) == string(before) || s.used.Load() != now.Add(25*time.Hour).Unix() {
		t.Fatal("a use after a day was not written")
	}
}

// A person's sessions are listed newest first.
func TestStoreOfNewestFirst(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, err := openStore(testRoot(t, t.TempDir()), now, personalIdle, 0)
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

// Under the enterprise profile an hour idle stales a session without ending it, a touch
// revives it, and a day from sign-in ends it whatever its use; a restart keeps the stale
// one and drops the ended one.
func TestStoreEnterprise(t *testing.T) {
	dir, now := t.TempDir(), time.Unix(1_800_000_000, 0)
	st, err := openStore(testRoot(t, dir), now, enterpriseIdle, enterpriseLife)
	if err != nil {
		t.Fatal(err)
	}
	s, old := testSession("p1", now), testSession("p2", now.Add(-enterpriseLife))
	for _, x := range []*session{s, old} {
		if err := st.add(x); err != nil {
			t.Fatal(err)
		}
	}
	get := func(at time.Time) (*session, bool) { return st.get(s.id, at, enterpriseIdle, enterpriseLife) }
	if got, stale := get(now.Add(59 * time.Minute)); got != s || stale {
		t.Fatalf("59 minutes in: %v %v", got, stale)
	}
	// That use moved the last use (5 minutes is the enterprise touch), so the hour counts
	// from minute 59.
	if got, stale := get(now.Add(2 * time.Hour)); got != s || !stale {
		t.Fatalf("an hour idle: %v stale %v; want kept and stale", got, stale)
	}
	again, err := openStore(testRoot(t, dir), now.Add(2*time.Hour), enterpriseIdle, enterpriseLife)
	if err != nil {
		t.Fatal(err)
	}
	if got, stale := again.get(s.id, now.Add(2*time.Hour), enterpriseIdle, enterpriseLife); got == nil || !stale {
		t.Fatalf("a restart dropped the stale session: %v %v", got, stale)
	}
	if got, _ := again.get(old.id, now.Add(2*time.Hour), enterpriseIdle, enterpriseLife); got != nil {
		t.Fatal("a restart kept a session past its life")
	}
	st.touch(s, now.Add(2*time.Hour), 0)
	if got, stale := get(now.Add(2*time.Hour + time.Minute)); got != s || stale {
		t.Fatalf("a touch did not revive the session: %v %v", got, stale)
	}
	// Used every half hour, it still ends a day after sign-in.
	for at := now.Add(150 * time.Minute); at.Before(now.Add(enterpriseLife)); at = at.Add(30 * time.Minute) {
		if got, stale := get(at); got != s || stale {
			t.Fatalf("at %v: %v %v", at.Sub(now), got, stale)
		}
	}
	if got, _ := get(now.Add(enterpriseLife)); got != nil {
		t.Fatal("a day from sign-in did not end the session")
	}
	if len(st.of("p1")) != 0 {
		t.Fatal("the ended session is still listed")
	}
}

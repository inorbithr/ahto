package identity

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/testwait"
)

// captureLog is what the global logger writes until the test ends. Call it before the
// fixture: the service's own goroutines log too, and they stop first that way.
func captureLog(t *testing.T) *testwait.Buffer {
	t.Helper()
	b, old := &testwait.Buffer{}, log.Logger
	log.Logger = zerolog.New(b).Level(zerolog.InfoLevel)
	t.Cleanup(func() { log.Logger = old })
	return b
}

// ended is one "session ended" line.
type ended struct{ Level, Message, Reason, Session, Credential string }

// ends is the "session ended" lines in b, oldest first.
func ends(t *testing.T, b *testwait.Buffer) (all []ended) {
	t.Helper()
	for line := range strings.Lines(b.String()) {
		var e ended
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatal(err)
		}
		if e.Message == "identity: session ended" {
			all = append(all, e)
		}
	}
	return all
}

// Each way a session ends is one info line with the reason, the session's id and its
// credential, and the log never holds the secret.
func TestSessionEndIsLogged(t *testing.T) {
	admin := func(t *testing.T, f *fixture) context.Context {
		return ctx(origin, sessionID(t, f.session(t, f.person(t, "p1", RoleAdmin, ""))))
	}
	for _, c := range []struct {
		why endReason
		end func(t *testing.T, f *fixture, dev crypto.Signer, secret string) error
	}{
		{endSignedOut, func(t *testing.T, f *fixture, _ crypto.Signer, secret string) error {
			_, err := f.client.SignOut(ctx(origin, sessionID(t, secret)), &identityv1.SignOutRequest{})
			return err
		}},
		{endRevoked, func(t *testing.T, f *fixture, _ crypto.Signer, secret string) error {
			id := sessionID(t, secret)
			_, err := f.client.RevokeSession(ctx(origin, id), &identityv1.RevokeSessionRequest{Id: id})
			return err
		}},
		{endPersonRemoved, func(t *testing.T, f *fixture, _ crypto.Signer, _ string) error {
			_, err := f.client.Revoke(admin(t, f), revokePerson("p2"))
			return err
		}},
		{endKeyRemoved, func(t *testing.T, f *fixture, dev crypto.Signer, _ string) error {
			key, err := p2p.KeyV2(dev)
			if err != nil {
				return err
			}
			_, err = f.client.Revoke(admin(t, f), &identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_CredentialId{CredentialId: hexKey(key)}})
			return err
		}},
		{endRekey, func(t *testing.T, f *fixture, _ crypto.Signer, secret string) error {
			f.svc.Checkpoints = logCommitter{f.log}
			r := &rekeyOver{fixture: f}
			_, r.next, _ = ed25519.GenerateKey(rand.Reader)
			r.key = p2p.TagEd25519(r.next.Public().(ed25519.PublicKey))
			r.admin = admin(t, f)
			q := r.open(t)
			f.clock = f.clock.Add(time.Minute)
			r.done(t, q)
			_, _ = f.client.GetSession(ctx(origin, sessionID(t, secret)), &identityv1.GetSessionRequest{})
			return nil
		}},
		{endIdle, func(t *testing.T, f *fixture, _ crypto.Signer, secret string) error {
			f.clock = f.clock.Add(personalIdle)
			_, _ = f.client.GetSession(ctx(origin, sessionID(t, secret)), &identityv1.GetSessionRequest{})
			return nil
		}},
	} {
		t.Run(string(c.why), func(t *testing.T) {
			b := captureLog(t)
			f := newFixture(t)
			f.writes()
			dev := f.person(t, "p2", RoleMember, "")
			secret := f.session(t, dev)
			if err := c.end(t, f, dev, secret); err != nil {
				t.Fatal(err)
			}
			wantEnd(t, b, sessionID(t, secret), c.why)
			if strings.Contains(b.String(), secret) {
				t.Error("the log holds the session's secret")
			}
		})
	}
	t.Run(string(endSuspended), func(t *testing.T) {
		b := captureLog(t)
		h := newHolderNet(t)
		id := sessionID(t, h.session(t, h.keys["p2"]))
		if _, err := h.client.Revoke(ctx(origin, sessionID(t, h.session(t, h.keys["p1"]))), revokePerson("p2")); err != nil {
			t.Fatal(err)
		}
		wantEnd(t, b, id, endSuspended)
	})
	t.Run(string(endUndelivered), func(t *testing.T) {
		b := captureLog(t)
		f := newFixture(t)
		// Outside a call there is no header to put the secret in.
		if _, err := f.svc.open(context.Background(), "p2", []byte{1, 2}, f.clock); err == nil {
			t.Fatal("a session whose secret could not be sent was opened")
		}
		if got := ends(t, b); len(got) != 1 || got[0].Reason != string(endUndelivered) || got[0].Credential != "0102" {
			t.Errorf("logged %+v; want one end, not_delivered", got)
		}
	})
}

// wantEnd waits for the session's end and checks its one line.
func wantEnd(t *testing.T, b *testwait.Buffer, id string, why endReason) {
	t.Helper()
	var got []ended
	testwait.Eventually(t, "the session's end is logged", func() bool {
		got = got[:0]
		for _, e := range ends(t, b) {
			if e.Session == id {
				got = append(got, e)
			}
		}
		return len(got) > 0
	})
	if len(got) != 1 || got[0].Reason != string(why) || got[0].Level != "info" {
		t.Errorf("logged %+v; want one info line, %q", got, why)
	}
	if k, err := hex.DecodeString(got[0].Credential); err != nil || len(k) == 0 {
		t.Errorf("the credential is logged as %q", got[0].Credential)
	}
}

// Sessions that passed a limit while the node was down end at its next start, with one line
// each and out of the file, so the start after that has nothing to say.
func TestSessionsOverALimitEndAtStart(t *testing.T) {
	const idle, life = 15 * time.Minute, 12 * time.Hour
	now := time.Unix(1_800_000_000, 0)
	for _, c := range []struct {
		why  endReason
		life time.Duration
		down time.Duration
	}{{endIdle, 0, idle}, {endLife, life, life}} {
		t.Run(string(c.why), func(t *testing.T) {
			b, dir := captureLog(t), t.TempDir()
			st, err := openStore(testRoot(t, dir), now, idle, c.life)
			if err != nil {
				t.Fatal(err)
			}
			later := now.Add(c.down)
			gone, kept := testSession("gone", now), testSession("kept", later)
			for _, s := range []*session{gone, kept} {
				if err := st.add(s); err != nil {
					t.Fatal(err)
				}
			}
			for range 2 {
				if st, err = openStore(testRoot(t, dir), later, idle, c.life); err != nil {
					t.Fatal(err)
				}
			}
			if all := st.of(""); len(all) != 1 || all[0].id != kept.id {
				t.Errorf("after the restart: %d sessions; want the one in use", len(all))
			}
			got := ends(t, b)
			if len(got) != 1 || got[0].Reason != string(c.why) || got[0].Session != hex.EncodeToString(gone.id[:]) {
				t.Errorf("two starts logged %+v; want one end, %q", got, c.why)
			}
		})
	}
}

// Nothing is logged for a session the store does not hold, or one the file still holds
// because the write failed.
func TestSessionThatDidNotEndIsNotLogged(t *testing.T) {
	b, dir, now := captureLog(t), t.TempDir(), time.Unix(1_800_000_000, 0)
	st, err := openStore(testRoot(t, dir), now, personalIdle, 0)
	if err != nil {
		t.Fatal(err)
	}
	s := testSession("p1", now)
	if err := st.add(s); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.end([32]byte{1}, endRevoked); ok || err != nil {
		t.Fatalf("end of an unknown session: %v %v", ok, err)
	}
	// A folder with the file's name makes the write fail.
	file := filepath.Join(dir, sessionFile)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(file, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := st.end(s.id, endRevoked); err == nil {
		t.Fatal("the write did not fail")
	}
	if personal(st, s.id, now) == nil {
		t.Error("a session the file still holds has ended")
	}
	if got := ends(t, b); len(got) != 0 {
		t.Errorf("logged %+v; want nothing", got)
	}
}

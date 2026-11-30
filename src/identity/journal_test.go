package identity

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

// journaled is every event in the node's journal, oldest first.
func journaled(t *testing.T, f *fixture) []*identityv1.AuditEvent {
	t.Helper()
	rows, names, err := f.svc.journal.index()
	if err != nil {
		t.Fatal(err)
	}
	rd := &auditReader{root: f.svc.journal.root, names: names}
	defer rd.close()
	evs := make([]*identityv1.AuditEvent, len(rows))
	for i := range rows {
		if evs[i], err = rd.event(&rows[i]); err != nil {
			t.Fatal(err)
		}
	}
	return evs
}

// lines is the raw text of every journal file.
func lines(t *testing.T, f *fixture) []byte {
	t.Helper()
	names, err := filepath.Glob(filepath.Join(f.dir, journalDir, "*.log"))
	if err != nil {
		t.Fatal(err)
	}
	var all []byte
	for _, n := range names {
		b, err := os.ReadFile(n)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, b...)
	}
	return all
}

// The journal keeps what a node did and refused: sign-ins, reauths, failed proofs,
// denied calls, revokes and sign-outs, each with who, on what and how it ended, and
// never a nonce, a signature or a secret.
func TestJournal(t *testing.T) {
	f := newFixture(t)
	g, _ := f.gateway(t)
	dev := f.person(t, "p1", RoleMember, "")
	f.person(t, "p2", RoleMember, "")
	key, _ := p2p.KeyV2(dev)

	resp, secret, err := f.signIn(ctx(origin, ""), dev, origin)
	if err != nil {
		t.Fatal(err)
	}
	id := sessionID(t, secret)
	if _, _, err := f.signIn(ctx(origin, id), dev, origin); err != nil {
		t.Fatal(err)
	}

	ch, err := f.client.CreateSignInChallenge(ctx(origin, ""), &identityv1.CreateSignInChallengeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	bad := make([]byte, 64)
	_, _ = rand.Read(bad)
	_, err = f.client.VerifySignIn(ctx(origin, ""), &identityv1.VerifySignInRequest{
		Nonce: ch.GetNonce(),
		Proof: &identityv1.VerifySignInRequest_Key{Key: &identityv1.KeySignature{CredentialId: hexKey(key), Signature: bad}},
	})
	if err == nil {
		t.Fatal("a bad signature signed in")
	}

	list, ok := g.Lookup("identity.ListSessions")
	if !ok {
		t.Fatal("no ListSessions")
	}
	if _, err := f.svc.Authorize(caller(t, secret), list, &identityv1.ListSessionsRequest{PersonId: "p2"}); err == nil {
		t.Fatal("a member listed another person's sessions")
	}

	other := f.session(t, dev)
	me := ctx(origin, id)
	if _, err := f.client.RevokeSession(me, &identityv1.RevokeSessionRequest{Id: sessionID(t, other)}); err != nil {
		t.Fatal(err)
	}
	var hdr metadata.MD
	if _, err := f.client.SignOut(me, &identityv1.SignOutRequest{}, grpc.Header(&hdr)); err != nil {
		t.Fatal(err)
	}

	type want struct{ action, person, target string }
	cred := hexKey(key)
	wants := []struct {
		want
		outcome identityv1.AuditEvent_Outcome
	}{
		{want{"session.sign_in", "p1", id}, identityv1.AuditEvent_OUTCOME_OK},
		{want{"session.reauth", "p1", id}, identityv1.AuditEvent_OUTCOME_OK},
		{want{"session.sign_in", "", cred}, identityv1.AuditEvent_OUTCOME_FAILED},
		{want{"call.denied", "p1", string(list.Method.FullName())}, identityv1.AuditEvent_OUTCOME_DENIED},
		{want{"session.sign_in", "p1", sessionID(t, other)}, identityv1.AuditEvent_OUTCOME_OK},
		{want{"session.revoke", "p1", sessionID(t, other)}, identityv1.AuditEvent_OUTCOME_OK},
		{want{"session.sign_out", "p1", id}, identityv1.AuditEvent_OUTCOME_OK},
	}
	evs := journaled(t, f)
	if len(evs) != len(wants) {
		t.Fatalf("%d events, want %d: %v", len(evs), len(wants), evs)
	}
	for i, w := range wants {
		e := evs[i]
		if e.GetAction() != w.action || e.GetActorPersonId() != w.person || e.GetTarget() != w.target || e.GetOutcome() != w.outcome {
			t.Errorf("event %d: %s %q %q %v; want %+v", i, e.GetAction(), e.GetActorPersonId(), e.GetTarget(), e.GetOutcome(), w)
		}
		if e.GetSeq() != uint64(i+1) || e.GetScope() != identityv1.AuditEvent_SCOPE_NODE {
			t.Errorf("event %d: seq %d scope %v", i, e.GetSeq(), e.GetScope())
		}
		if w.person != "" && e.GetActorCredentialId() != cred {
			t.Errorf("event %d: credential %q, want the device key", i, e.GetActorCredentialId())
		}
	}
	if r := evs[2].GetReason(); !strings.HasPrefix(r, "Unauthenticated: ") {
		t.Errorf("a failed proof's reason: %q", r)
	}
	if resp.GetSession().GetId() != id {
		t.Fatalf("session id %q, want %q", resp.GetSession().GetId(), id)
	}

	raw := lines(t, f)
	for name, b := range map[string][]byte{
		"nonce": []byte(hex.EncodeToString(ch.GetNonce())), "signature": []byte(hex.EncodeToString(bad)),
		"secret": []byte(secret), "other secret": []byte(other),
	} {
		if bytes.Contains(raw, b) {
			t.Errorf("the journal holds a %s", name)
		}
	}
}

// A line whose write did not finish is cut at start, and the sequence and the hash chain
// go on from the last whole line.
func TestJournalTornTail(t *testing.T) {
	f := newFixture(t)
	dev := f.person(t, "p1", RoleMember, "")
	f.session(t, dev)
	before := journaled(t, f)
	if len(before) != 1 {
		t.Fatalf("%d events", len(before))
	}
	name := filepath.Join(f.dir, journalDir, f.clock.UTC().Format(time.DateOnly)+".log")
	whole, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	fh, err := os.OpenFile(name, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fh.WriteString(`{"seq":2,"time":"20`); err != nil {
		t.Fatal(err)
	}
	if err := fh.Close(); err != nil {
		t.Fatal(err)
	}

	f.boot(t)
	f.session(t, dev)
	after := journaled(t, f)
	if len(after) != 2 || after[1].GetSeq() != 2 {
		t.Fatalf("after the torn tail: %v", after)
	}
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(b, whole) || bytes.Contains(b, []byte(`"time":"20{`)) {
		t.Fatalf("the torn line was not cut:\n%s", b)
	}
	h := before[0].GetEntryHash()
	if !bytes.Contains(b, []byte(`"prev":"`+hex.EncodeToString(h)+`"`)) {
		t.Fatal("the next line does not chain to the last whole one")
	}
}

// Past journalRate events in one second the journal counts, and writes the count once the
// second is over, or at close.
func TestJournalRate(t *testing.T) {
	f := newFixture(t)
	j := f.svc.journal
	for range journalRate + 50 {
		j.note(f.clock, record{Action: "call.denied", Outcome: "denied"})
	}
	if n := len(journaled(t, f)); n != journalRate {
		t.Fatalf("%d events in the second, want %d", n, journalRate)
	}
	j.note(f.clock.Add(time.Second), record{Action: "call.denied", Outcome: "denied"})
	evs := journaled(t, f)
	if len(evs) != journalRate+2 {
		t.Fatalf("%d events, want %d", len(evs), journalRate+2)
	}
	s := evs[journalRate]
	if s.GetAction() != "audit.suppressed" || s.GetTarget() != strconv.Itoa(50) || s.GetOutcome() != identityv1.AuditEvent_OUTCOME_OK {
		t.Fatalf("the count: %v", s)
	}

	for range journalRate + 3 {
		j.note(f.clock.Add(2*time.Second), record{Action: "call.denied", Outcome: "denied"})
	}
	f.clock = f.clock.Add(2 * time.Second)
	if err := f.svc.Close(); err != nil {
		t.Fatal(err)
	}
	raw := lines(t, f)
	if !bytes.Contains(raw[bytes.LastIndexByte(raw[:len(raw)-1], '\n')+1:], []byte(`"action":"audit.suppressed","target":"3"`)) {
		t.Fatal("close did not write the count")
	}
}

package identity

import (
	"context"
	"crypto"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/types/known/durationpb"
)

// shareFixture is a network with an admin and a session for the Share sheet's calls.
func shareFixture(t *testing.T) (*fixture, context.Context) {
	t.Helper()
	f := newFixture(t)
	f.writes()
	return f, ctx(origin, sessionID(t, f.session(t, f.person(t, "p1", RoleAdmin, ""))))
}

func (f *fixture) peek(token string) (*identityv1.PeekInviteResponse, error) {
	return f.client.PeekInvite(ctx(origin, ""), &identityv1.PeekInviteRequest{Token: token})
}

// The page's peek checks a token without spending it and shows no token, code, person or email; an unknown or
// malformed token is one refusal, and the sender's name comes from the record beside the log.
func TestInvitePeekRevealsNoSecret(t *testing.T) {
	f, as := shareFixture(t)
	cr, err := f.client.CreateInvite(as, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER, DisplayName: "Dana", RequireCode: true, InviteeName: "Sam", InviteeEmail: "sam@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	if want := origin + "/invite#" + cr.GetToken(); cr.GetLink() != want {
		t.Errorf("link = %q, want origin + /invite#token", cr.GetLink())
	}
	if !regexp.MustCompile(`^[0-9]{6}$`).MatchString(cr.GetCode()) {
		t.Fatalf("code = %q, want 6 digits", cr.GetCode())
	}
	got, err := f.peek(cr.GetToken())
	if err != nil {
		t.Fatal(err)
	}
	if got.GetDisplayName() != "Dana" || got.GetState() != identityv1.PeekInviteResponse_STATE_NEEDS_CODE || !got.GetReadOnly() ||
		got.GetAccessTtl().AsDuration() != testerAccess || got.GetExpiresAt().AsTime().Sub(f.clock) != testerInviteTTL {
		t.Errorf("peek = %v", got)
	}
	// The answer and the list hold none of the secrets, and no person (the sender's id is not shown).
	text := prototext.Format(got)
	list, err := f.client.ListInvites(as, &identityv1.ListInvitesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	listed := prototext.Format(list)
	for what, secret := range map[string]string{"token": cr.GetToken(), "code": cr.GetCode()} {
		if strings.Contains(text, secret) || strings.Contains(listed, secret) {
			t.Errorf("the %s is in a peek or a list", what)
		}
	}
	if strings.Contains(text, "p1") || strings.Contains(text, "Sam") || strings.Contains(text, "example.test") {
		t.Errorf("the peek names a person or an email: %s", text)
	}
	if !strings.Contains(listed, "sam@example.test") || !strings.Contains(listed, `"Sam"`) {
		t.Errorf("the admin's list lacks the invitee: %s", listed)
	}
	unknown := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	for _, tok := range []string{unknown, "zz", ""} {
		if _, err := f.peek(tok); status.Code(err) != codes.NotFound {
			t.Errorf("token %q: %v, want NotFound", tok, err)
		}
	}
	if _, err := f.client.CreateInvite(as, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER, InviteeEmail: "nobody"}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("an email with no @: %v", err)
	}
	// Guessed tokens are limited per client address on a public node, so the space cannot be walked.
	f.svc.Public = true
	from := metadata.NewIncomingContext(context.Background(), metadata.Pairs(protocol.MDAddr, "203.0.113.7"))
	limited := false
	for range signInRate.Burst + 3 {
		if _, err := f.svc.PeekInvite(from, &identityv1.PeekInviteRequest{Token: unknown}); status.Code(err) == codes.ResourceExhausted {
			limited = true
		}
	}
	if !limited {
		t.Error("peeks are not limited on a public node")
	}
}

// The tester defaults: a read-only invite lives 72 hours and gives 90 days when it says nothing,
// another role keeps 7 days and no end, and the maximums hold (30 days to use, a year of access).
func TestTesterInviteDefaults(t *testing.T) {
	f, as := shareFixture(t)
	for _, c := range []struct {
		name       string
		req        *identityv1.CreateInviteRequest
		ttl, acc   time.Duration
		invalidErr bool
	}{
		{"tester", &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER}, 72 * time.Hour, 90 * day, false},
		{"tester names both", &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER, Ttl: durationpb.New(24 * time.Hour), AccessTtl: durationpb.New(7 * day)}, 24 * time.Hour, 7 * day, false},
		{"tester, access to a year", &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER, AccessTtl: durationpb.New(365 * day)}, 72 * time.Hour, 365 * day, false},
		{"tester, access over a year", &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER, AccessTtl: durationpb.New(366 * day)}, 0, 0, true},
		{"member with a write grant", &identityv1.CreateInviteRequest{Grants: []string{"read", "tasks.write"}}, 7 * day, 0, false},
		{"admin", &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_ADMIN}, 7 * day, 0, false},
	} {
		inv, err := f.client.CreateInvite(as, c.req)
		if c.invalidErr {
			if status.Code(err) != codes.InvalidArgument {
				t.Errorf("%s: %v, want InvalidArgument", c.name, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := inv.GetInvite().GetExpiresAt().AsTime().Sub(f.clock); got != c.ttl {
			t.Errorf("%s: lives %v, want %v", c.name, got, c.ttl)
		}
		if got := inv.GetInvite().GetAccessTtl().AsDuration(); got != c.acc {
			t.Errorf("%s: access %v, want %v", c.name, got, c.acc)
		}
	}
}

// A link works once. After it is used, or its 72 hours are over, the page's peek says used or expired,
// a join with it is refused, and the sender's journal gets one event for the use and one for each
// try on the dead link; a revoked invite reads as expired.
func TestInviteUsedExpiredAndEvents(t *testing.T) {
	f, as := shareFixture(t)
	events := func(action string) []*identityv1.AuditEvent {
		t.Helper()
		got, err := f.client.ListAuditEvents(as, &identityv1.ListAuditEventsRequest{Action: action, PageSize: 200})
		if err != nil {
			t.Fatal(err)
		}
		return got.GetEvents()
	}
	mk := func() (token, id string) {
		cr, err := f.client.CreateInvite(as, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER, DisplayName: "Dana"})
		if err != nil {
			t.Fatal(err)
		}
		return cr.GetToken(), cr.GetInvite().GetId()
	}
	used, usedID := mk()
	resp, _, err := f.accept(ctx(origin, ""), used, newDevice(t), possession)
	if err != nil {
		t.Fatal(err)
	}
	person := resp.GetPerson().GetId()
	if ev := events("invite.used"); len(ev) != 1 || ev[0].GetTarget() != usedID || ev[0].GetActorPersonId() != person || ev[0].GetOutcome() != identityv1.AuditEvent_OUTCOME_OK {
		t.Fatalf("invite.used events: %v", ev)
	}
	if got, err := f.peek(used); err != nil || got.GetState() != identityv1.PeekInviteResponse_STATE_USED || got.GetUsedDeviceKind() != "command line" {
		t.Fatalf("a used link: %v %v", got, err)
	}
	if _, _, err := f.accept(ctx(origin, ""), used, newDevice(t), possession); status.Code(err) != codes.Unauthenticated {
		t.Errorf("a second join: %v", err)
	}
	// The page's peek and the join each noted one try on the used link.
	if ev := events("invite.refused"); len(ev) != 2 || ev[0].GetTarget() != usedID || !strings.Contains(ev[0].GetReason(), "used") {
		t.Fatalf("the try on a used link: %v", ev)
	}

	// Expired: a peek says so once in the journal, however often the page is opened; a join is refused and noted.
	late, _ := mk()
	f.clock = f.clock.Add(73 * time.Hour)
	for range 3 {
		if got, err := f.peek(late); err != nil || got.GetState() != identityv1.PeekInviteResponse_STATE_EXPIRED {
			t.Fatalf("an expired link: %v %v", got, err)
		}
	}
	if n := len(events("invite.refused")); n != 3 {
		t.Errorf("three page loads of one expired link left %d refused events in all, want 3 (one new)", n)
	}
	if _, _, err := f.accept(ctx(origin, ""), late, newDevice(t), possession); status.Code(err) != codes.Unauthenticated {
		t.Errorf("an expired join: %v", err)
	}
	if n := len(events("invite.refused")); n != 4 {
		t.Errorf("refused events = %d, want 4", n)
	}

	// Revoked reads as expired; the list says revoked.
	f.clock = f.clock.Add(-73 * time.Hour)
	rev, revID := mk()
	if _, err := f.client.Revoke(as, &identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_InviteId{InviteId: revID}}); err != nil {
		t.Fatal(err)
	}
	if got, err := f.peek(rev); err != nil || got.GetState() != identityv1.PeekInviteResponse_STATE_REVOKED {
		t.Errorf("a revoked link: %v %v", got, err)
	}
}

// With a code, a join needs it: none is a mistake that counts for nothing, a wrong one counts toward
// five and the fifth burns the invite for good (the right code too, and in the log), and the node keeps
// only a salted hash of the code, never the code.
func TestInviteCodeRequiredAndBurn(t *testing.T) {
	f, as := shareFixture(t)
	mk := func() *identityv1.CreateInviteResponse {
		cr, err := f.client.CreateInvite(as, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER, RequireCode: true})
		if err != nil {
			t.Fatal(err)
		}
		return cr
	}
	a := mk()
	// Only the hash is on disk.
	disk, err := os.ReadFile(filepath.Join(f.dir, inviteMetaFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(disk), a.GetCode()) || strings.Contains(string(disk), a.GetToken()) || !strings.Contains(string(disk), `"hash"`) {
		t.Errorf("the record is %s", disk)
	}
	if _, _, err := f.accept(ctx(origin, ""), a.GetToken(), newDevice(t), possession); status.Code(err) != codes.InvalidArgument {
		t.Errorf("no code: %v", err)
	}
	wrong := "000000"
	if a.GetCode() == wrong {
		wrong = "000001"
	}
	for i := 1; i <= 3; i++ {
		if _, _, err := f.acceptCode(ctx(origin, ""), a.GetToken(), wrong, newDevice(t), possession); status.Code(err) != codes.Unauthenticated {
			t.Fatalf("wrong code %d: %v", i, err)
		}
	}
	// The right code still works after three wrong ones (the empty one counted for nothing), once.
	resp, _, err := f.acceptCode(ctx(origin, ""), a.GetToken(), a.GetCode(), newDevice(t), possession)
	if err != nil {
		t.Fatalf("the right code: %v", err)
	}
	disk, _ = os.ReadFile(filepath.Join(f.dir, inviteMetaFile))
	if strings.Contains(string(disk), `"hash":"`) && strings.Count(string(disk), `"hash":"`) > 1 {
		t.Errorf("a used invite keeps a code hash: %s", disk)
	}

	// Five wrong codes burn it.
	b := mk()
	for i := 1; i <= codeTries; i++ {
		if _, _, err := f.acceptCode(ctx(origin, ""), b.GetToken(), wrong, newDevice(t), possession); status.Code(err) != codes.Unauthenticated {
			t.Fatalf("wrong code %d: %v", i, err)
		}
	}
	if _, _, err := f.acceptCode(ctx(origin, ""), b.GetToken(), b.GetCode(), newDevice(t), possession); status.Code(err) != codes.Unauthenticated {
		t.Errorf("the right code after the burn: %v", err)
	}
	inv, _ := f.log.Snapshot().Invite([32]byte(mustHex(t, b.GetInvite().GetId())))
	if !inv.Revoked {
		t.Error("the burned invite is not closed in the log")
	}
	list, _ := f.client.ListInvites(as, &identityv1.ListInvitesRequest{})
	var phases []identityv1.Invite_Phase
	for _, i := range list.GetInvites() {
		phases = append(phases, i.GetPhase())
	}
	if len(phases) != 2 || phases[0] != identityv1.Invite_PHASE_USED || phases[1] != identityv1.Invite_PHASE_BURNED {
		t.Errorf("phases = %v, want used then burned (person %s)", phases, resp.GetPerson().GetId())
	}
	for _, act := range []string{"invite.code_wrong", "invite.burned"} {
		ev, _ := f.client.ListAuditEvents(as, &identityv1.ListAuditEventsRequest{Action: act, PageSize: 200})
		if len(ev.GetEvents()) == 0 {
			t.Errorf("no %s event", act)
		}
	}
	// A restart keeps the record: the burn holds.
	f.boot(t)
	if _, _, err := f.acceptCode(ctx(origin, ""), b.GetToken(), b.GetCode(), newDevice(t), possession); status.Code(err) != codes.Unauthenticated {
		t.Errorf("the burned invite after a restart: %v", err)
	}
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The Share sheet's list: sent, then used with when and from what and the person in force, then the end of the access
// and, once the person is revoked, their revoked state; and revoking the person cuts their session at once.
func TestInviteListStatesAndRevokeCuts(t *testing.T) {
	f, as := shareFixture(t)
	cr, err := f.client.CreateInvite(as, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER, DisplayName: "Dana"})
	if err != nil {
		t.Fatal(err)
	}
	row := func() *identityv1.Invite {
		l, err := f.client.ListInvites(as, &identityv1.ListInvitesRequest{})
		if err != nil || len(l.GetInvites()) != 1 {
			t.Fatalf("list: %v %v", l, err)
		}
		return l.GetInvites()[0]
	}
	if r := row(); r.GetPhase() != identityv1.Invite_PHASE_SENT || r.GetDisplayName() != "Dana" || r.GetUsedAt() != nil {
		t.Fatalf("sent: %v", r)
	}
	resp, secret, err := f.accept(ctx(origin, ""), cr.GetToken(), newDevice(t), possession)
	if err != nil {
		t.Fatal(err)
	}
	r := row()
	if r.GetPhase() != identityv1.Invite_PHASE_USED || r.GetUsedByPersonId() != resp.GetPerson().GetId() || r.GetUsedClient() != "test" ||
		r.GetPersonState() != identityv1.State_STATE_ACTIVE || !r.GetUsedAt().AsTime().Equal(f.clock) || r.GetAccessExpiresAt().AsTime().Sub(f.clock) != testerAccess {
		t.Fatalf("used: %v", r)
	}
	g, _ := f.gateway(t)
	ping, _ := g.Lookup("base.Ping")
	tc := caller(t, secret)
	if _, err := f.svc.Authorize(tc, ping, nil); err != nil {
		t.Fatalf("before the revoke: %v", err)
	}
	rv, err := f.client.Revoke(as, revokePerson(resp.GetPerson().GetId()))
	if err != nil {
		t.Fatal(err)
	}
	if rv.GetClosedSessions() != 1 {
		t.Errorf("closed_sessions = %d, want 1 (closed_connections %d)", rv.GetClosedSessions(), rv.GetClosedConnections())
	}
	if _, err := f.svc.Authorize(tc, ping, nil); status.Code(err) != codes.Unauthenticated {
		t.Errorf("the revoked person's session: %v, want Unauthenticated", err)
	}
	if r := row(); r.GetPersonState() != identityv1.State_STATE_REVOKED {
		t.Errorf("after the revoke: person_state %v", r.GetPersonState())
	}
}

// No journal line, event or record of the node holds a token, a code or a session secret.
func TestInviteNoSecretInJournal(t *testing.T) {
	f, as := shareFixture(t)
	cr, err := f.client.CreateInvite(as, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER, RequireCode: true, DisplayName: "Dana"})
	if err != nil {
		t.Fatal(err)
	}
	_, _, _ = f.acceptCode(ctx(origin, ""), cr.GetToken(), "999999", newDevice(t), possession)
	_, secret, err := f.acceptCode(ctx(origin, ""), cr.GetToken(), cr.GetCode(), newDevice(t), possession)
	if err != nil {
		t.Fatal(err)
	}
	_, _, _ = f.accept(ctx(origin, ""), cr.GetToken(), newDevice(t), possession) // a try on the used link
	if _, err := f.peek(cr.GetToken()); err != nil {
		t.Fatal(err)
	}
	var all strings.Builder
	files, _ := filepath.Glob(filepath.Join(f.dir, "audit", "*.log"))
	for _, name := range files {
		b, _ := os.ReadFile(name)
		all.Write(b)
	}
	ev, _ := f.client.ListAuditEvents(as, &identityv1.ListAuditEventsRequest{PageSize: 200})
	all.WriteString(prototext.Format(ev))
	if all.Len() == 0 {
		t.Fatal("no journal was read")
	}
	tokenBytes, _ := base64.RawURLEncoding.DecodeString(cr.GetToken())
	for what, secret := range map[string]string{"token": cr.GetToken(), "token in hex": hex.EncodeToString(tokenBytes), "session secret": secret} {
		if strings.Contains(all.String(), secret) {
			t.Errorf("the %s is in the journal or the events", what)
		}
	}
	// The code is checked field by field, so a run of its digits in a time or a hash is not mistaken for it.
	for _, line := range strings.Split(all.String(), "\n") {
		for _, field := range regexp.MustCompile(`"(?:action|person|credential|target|outcome|reason)":"([^"]*)"`).FindAllStringSubmatch(line, -1) {
			if strings.Contains(field[1], cr.GetCode()) {
				t.Errorf("the code is in %q", field[0])
			}
		}
	}
}

// A code is enforced from the log's own flag, so a node with the same log but no record of the code
// (another gateway of the network, or this one after the file was lost) refuses the invite with no
// code, and peeks it as unusable, instead of admitting without one.
func TestInviteCodeFailsClosedWithoutRecord(t *testing.T) {
	f, as := shareFixture(t)
	cr, err := f.client.CreateInvite(as, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER, RequireCode: true})
	if err != nil {
		t.Fatal(err)
	}
	if !cr.GetInvite().GetCodeRequired() {
		t.Fatal("the log does not say the invite needs a code")
	}
	f.dir = t.TempDir() // a second service on the same log, with its own folder
	f.boot(t)
	f.writes()
	if _, err := f.peek(cr.GetToken()); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("peek on the other node: %v, want FailedPrecondition", err)
	}
	for _, code := range []string{"", "000000", cr.GetCode()} {
		if _, _, err := f.acceptCode(ctx(origin, ""), cr.GetToken(), code, newDevice(t), possession); status.Code(err) != codes.FailedPrecondition {
			t.Errorf("a join with code %q on the other node: %v, want FailedPrecondition", code, err)
		}
	}
	inv, _ := f.log.Snapshot().Invite([32]byte(mustHex(t, cr.GetInvite().GetId())))
	if inv.UsedBy != "" {
		t.Error("the invite was used on a node that holds no code")
	}
}

// Parallel wrong codes are counted before they are compared: at most codeTries are answered as wrong
// and the burn closes the invite in the log. A right code is held in redeemCode (codePause) while the
// wrong ones run, so both orders are exercised every time: held after its compare, the burn comes first
// and the right code is refused; held after its admission, the wrong codes are refused without a try
// and the right code joins.
func TestInviteCodeTriesRace(t *testing.T) {
	for _, admitted := range []bool{false, true} {
		t.Run(fmt.Sprintf("held after admit=%v", admitted), func(t *testing.T) {
			f, as := shareFixture(t)
			cr, err := f.client.CreateInvite(as, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER, RequireCode: true})
			if err != nil {
				t.Fatal(err)
			}
			reached, resume := make(chan struct{}), make(chan struct{})
			f.svc.codePause = func(at bool) {
				if at == admitted {
					close(reached)
					<-resume
				}
			}
			var rightErr error
			rightDone := make(chan struct{})
			go func() {
				defer close(rightDone)
				_, _, rightErr = f.acceptCode(ctx(origin, ""), cr.GetToken(), cr.GetCode(), newDevice(t), possession)
			}()
			select {
			case <-reached:
			case <-time.After(10 * time.Second):
				t.Fatal("the right code never reached the hold")
			}
			var wg sync.WaitGroup
			var mu sync.Mutex
			wrong := 0
			for i := 0; i < 20; i++ {
				code := fmt.Sprintf("%06d", i)
				if code == cr.GetCode() {
					code = "999999"
				}
				wg.Add(1)
				go func() {
					defer wg.Done()
					_, _, err := f.acceptCode(ctx(origin, ""), cr.GetToken(), code, newDevice(t), possession)
					if status.Code(err) == codes.Unauthenticated && strings.Contains(err.Error(), "code is wrong") {
						mu.Lock()
						wrong++
						mu.Unlock()
					}
				}()
			}
			wg.Wait()
			close(resume)
			<-rightDone
			if wrong > codeTries {
				t.Errorf("%d answers said the code is wrong, want at most %d", wrong, codeTries)
			}
			inv, _ := f.log.Snapshot().Invite([32]byte(mustHex(t, cr.GetInvite().GetId())))
			m := f.svc.invites.get(cr.GetInvite().GetId())
			if admitted {
				if rightErr != nil || inv.UsedBy == "" {
					t.Errorf("the right code held after its admission: err = %v, used by %q, want a join", rightErr, inv.UsedBy)
				}
				if wrong != 0 || m.Burned || inv.Revoked {
					t.Errorf("wrong codes during an admitted join: %d answered wrong, burned %v, revoked %v; want none", wrong, m.Burned, inv.Revoked)
				}
				return
			}
			if rightErr == nil || inv.UsedBy != "" {
				t.Errorf("the right code held before its admission: err = %v, used by %q, want a refusal", rightErr, inv.UsedBy)
			}
			if !m.Burned || !inv.Revoked {
				t.Errorf("the wrong codes did not burn the invite: burned %v, revoked %v", m.Burned, inv.Revoked)
			}
		})
	}
}

// failWriter is a membership log that cannot be written.
type failWriter struct{}

func (failWriter) Add(crypto.Signer, p2p.Draft, time.Duration) ([]byte, error) {
	return nil, errors.New("down")
}

// A burn that cannot be written to the log is not dropped: the caller gets the error, the invite stays
// closed on this node, and the next try writes the burn.
func TestInviteBurnReachesTheLog(t *testing.T) {
	f, as := shareFixture(t)
	cr, err := f.client.CreateInvite(as, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER, RequireCode: true})
	if err != nil {
		t.Fatal(err)
	}
	id := cr.GetInvite().GetId()
	f.svc.Writer = failWriter{}
	var last error
	for range codeTries {
		_, _, last = f.acceptCode(ctx(origin, ""), cr.GetToken(), "000000", newDevice(t), possession)
	}
	if status.Code(last) != codes.Unavailable {
		t.Fatalf("the burning try: %v, want the log's error (Unavailable)", last)
	}
	if inv, _ := f.log.Snapshot().Invite([32]byte(mustHex(t, id))); inv.Revoked {
		t.Fatal("the log was written although the writer is down")
	}
	f.writes()
	if _, _, err := f.acceptCode(ctx(origin, ""), cr.GetToken(), cr.GetCode(), newDevice(t), possession); status.Code(err) != codes.Unauthenticated {
		t.Errorf("the right code after the burn: %v", err)
	}
	if inv, _ := f.log.Snapshot().Invite([32]byte(mustHex(t, id))); !inv.Revoked {
		t.Error("the next try did not write the burn to the log")
	}
}

// The node's records do not outlive their invites: one is dropped seven days after its invite ends
// (used, expired, revoked or burned), one the log never got is dropped, and a record whose log
// write failed is taken back at once.
func TestInviteRecordsAreErased(t *testing.T) {
	f, as := shareFixture(t)
	mk := func(req *identityv1.CreateInviteRequest) *identityv1.CreateInviteResponse {
		req.Role = identityv1.Role_ROLE_MEMBER
		req.InviteeName, req.InviteeEmail, req.DisplayName = "Sam", "sam@example.test", "Dana"
		cr, err := f.client.CreateInvite(as, req)
		if err != nil {
			t.Fatal(err)
		}
		return cr
	}
	used, expired, revoked, open := mk(&identityv1.CreateInviteRequest{}), mk(&identityv1.CreateInviteRequest{}), mk(&identityv1.CreateInviteRequest{}), mk(&identityv1.CreateInviteRequest{Ttl: durationpb.New(30 * day)})
	if _, _, err := f.accept(ctx(origin, ""), used.GetToken(), newDevice(t), possession); err != nil {
		t.Fatal(err)
	}
	if _, err := f.client.Revoke(as, &identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_InviteId{InviteId: revoked.GetInvite().GetId()}}); err != nil {
		t.Fatal(err)
	}
	has := func(cr *identityv1.CreateInviteResponse) bool {
		return f.svc.invites.get(cr.GetInvite().GetId()).IEmail != ""
	}
	list := func() {
		t.Helper()
		if _, err := f.client.ListInvites(as, &identityv1.ListInvitesRequest{}); err != nil {
			t.Fatal(err)
		}
	}
	list()
	for name, cr := range map[string]*identityv1.CreateInviteResponse{"used": used, "expired": expired, "revoked": revoked, "open": open} {
		if !has(cr) {
			t.Errorf("%s: the record is gone at once", name)
		}
	}
	// The grace is seven days after an end. The used and the revoked invite ended on day 0, the 72 hour
	// ones on day 3.
	f.clock = f.clock.Add(6 * day)
	list()
	if !has(used) || !has(revoked) || !has(expired) {
		t.Errorf("a record was dropped inside its grace: used %v revoked %v expired %v", has(used), has(revoked), has(expired))
	}
	f.clock = f.clock.Add(2 * day) // day 8
	list()
	if has(used) || has(revoked) {
		t.Errorf("an ended invite's record outlived its grace: used %v revoked %v", has(used), has(revoked))
	}
	if !has(expired) {
		t.Error("an expired invite's record was dropped before its grace ended")
	}
	f.clock = f.clock.Add(3 * day) // day 11
	list()
	if has(expired) {
		t.Error("an expired invite's record outlived its grace")
	}
	if !has(open) {
		t.Error("an open invite lost its record")
	}
	// The log keeps what it kept: the rows are still listed, only the node's extras are gone.
	if l, _ := f.client.ListInvites(as, &identityv1.ListInvitesRequest{}); len(l.GetInvites()) != 4 {
		t.Errorf("the list has %d rows, want 4", len(l.GetInvites()))
	}

	// A record with no invite in the log (a crash between the two writes) goes after a short wait.
	if err := f.svc.invites.update("ab", func(m *inviteMeta) bool { m.IEmail, m.At = "x@example.test", f.clock.Unix(); return true }); err != nil {
		t.Fatal(err)
	}
	list()
	if f.svc.invites.get("ab").IEmail == "" {
		t.Error("a fresh orphan record was dropped at once")
	}
	f.clock = f.clock.Add(time.Hour)
	list()
	if f.svc.invites.get("ab").IEmail != "" {
		t.Error("an orphan record was kept")
	}

	// A log write that fails takes the record back.
	before := len(f.svc.invites.ids())
	f.svc.Writer = failWriter{}
	if _, err := f.client.CreateInvite(as, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER, InviteeEmail: "y@example.test"}); err == nil {
		t.Fatal("an invite was made with the log down")
	}
	if n := len(f.svc.invites.ids()); n != before {
		t.Errorf("a failed create left %d records, want %d", n, before)
	}
}

// Removing a person drops what the node kept of the invite they joined with.
func TestInviteRecordGoesWithThePerson(t *testing.T) {
	f, as := shareFixture(t)
	cr, err := f.client.CreateInvite(as, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER, InviteeName: "Sam", InviteeEmail: "sam@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	resp, _, err := f.accept(ctx(origin, ""), cr.GetToken(), newDevice(t), possession)
	if err != nil {
		t.Fatal(err)
	}
	id := cr.GetInvite().GetId()
	if f.svc.invites.get(id).IEmail == "" {
		t.Fatal("no record before the removal")
	}
	if _, err := f.client.Revoke(as, revokePerson(resp.GetPerson().GetId())); err != nil {
		t.Fatal(err)
	}
	for range 300 {
		if f.svc.invites.get(id).IEmail == "" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("the invitee's record outlived the person")
}

// On a node that is not public, peeks and joins are limited per client address too.
func TestInviteCallsLimitedOnAnyNode(t *testing.T) {
	f, _ := shareFixture(t)
	if f.svc.Public {
		t.Fatal("the fixture is public")
	}
	from := func(addr string) context.Context {
		return metadata.NewIncomingContext(context.Background(), metadata.Pairs(protocol.MDAddr, addr))
	}
	unknown := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	limited := false
	for range inviteRate.Burst + 5 {
		if _, err := f.svc.PeekInvite(from("203.0.113.7"), &identityv1.PeekInviteRequest{Token: unknown}); status.Code(err) == codes.ResourceExhausted {
			limited = true
		}
	}
	if !limited {
		t.Error("peeks are not limited on a node that is not public")
	}
	if _, err := f.svc.PeekInvite(from("198.51.100.9"), &identityv1.PeekInviteRequest{Token: unknown}); status.Code(err) == codes.ResourceExhausted {
		t.Error("one address drained another's bucket")
	}
	limited = false
	for range inviteRate.Burst + 5 {
		if _, err := f.svc.AcceptInvite(from("203.0.113.7"), &identityv1.AcceptInviteRequest{}); status.Code(err) == codes.ResourceExhausted {
			limited = true
		}
	}
	if !limited {
		t.Error("joins are not limited on a node that is not public")
	}
}

// Many tries on one dead link write one audit event for the join, not one per try.
func TestInviteDeadLinkNotedOnce(t *testing.T) {
	f, as := shareFixture(t)
	cr, err := f.client.CreateInvite(as, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.accept(ctx(origin, ""), cr.GetToken(), newDevice(t), possession); err != nil {
		t.Fatal(err)
	}
	for range 8 {
		_, _, _ = f.accept(ctx(origin, ""), cr.GetToken(), newDevice(t), possession)
	}
	ev, err := f.client.ListAuditEvents(as, &identityv1.ListAuditEventsRequest{Action: "invite.refused", PageSize: 200})
	if err != nil || len(ev.GetEvents()) != 1 {
		t.Errorf("refused events = %d (%v), want 1", len(ev.GetEvents()), err)
	}
}

// A right code followed by a join that fails (the log is down) gives its try back: only wrong codes use
// up the five, and the right code still works once the log is back.
func TestInviteRightCodeFailedJoinKeepsTries(t *testing.T) {
	f, as := shareFixture(t)
	cr, err := f.client.CreateInvite(as, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER, RequireCode: true})
	if err != nil {
		t.Fatal(err)
	}
	id := cr.GetInvite().GetId()
	for range 2 {
		if _, _, err := f.acceptCode(ctx(origin, ""), cr.GetToken(), "000000", newDevice(t), possession); status.Code(err) != codes.Unauthenticated {
			t.Fatalf("a wrong code: %v", err)
		}
	}
	if left := f.svc.invites.get(id).Left; left != codeTries-2 {
		t.Fatalf("tries left = %d, want %d", left, codeTries-2)
	}
	f.svc.Writer = failWriter{}
	for range 4 { // more failed joins than tries would be if each kept its own
		if _, _, err := f.acceptCode(ctx(origin, ""), cr.GetToken(), cr.GetCode(), newDevice(t), possession); err == nil {
			t.Fatal("a join succeeded with the log down")
		}
	}
	if m := f.svc.invites.get(id); m.Left != codeTries-2 || m.Burned || m.Admit {
		t.Errorf("after failed joins: left %d burned %v admit %v, want %d, false, false", m.Left, m.Burned, m.Admit, codeTries-2)
	}
	f.writes()
	if _, _, err := f.acceptCode(ctx(origin, ""), cr.GetToken(), cr.GetCode(), newDevice(t), possession); err != nil {
		t.Errorf("the right code once the log is back: %v", err)
	}
}

// A service that keeps running sweeps the records of ended invites on its own, with no call to list or
// create: the clock moves past the grace and the record goes.
func TestInviteRecordsSweptWhileRunning(t *testing.T) {
	old := invitePruneEvery
	invitePruneEvery = 5 * time.Millisecond
	t.Cleanup(func() { invitePruneEvery = old })
	f, as := shareFixture(t)
	cr, err := f.client.CreateInvite(as, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER, InviteeEmail: "sam@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	id := cr.GetInvite().GetId()
	time.Sleep(30 * time.Millisecond)
	if f.svc.invites.get(id).IEmail == "" {
		t.Fatal("an open invite's record was swept")
	}
	f.setClock(f.nowLocked().Add(testerInviteTTL + inviteGrace + time.Hour)) // the invite expired, and its grace is over
	for range 400 {
		if f.svc.invites.get(id).IEmail == "" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("the record outlived its grace on a running service")
}

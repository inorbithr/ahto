package identity

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/internal/paging"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	// PossessionContext opens the text a new device key signs to prove it holds its key.
	PossessionContext = "ahto-poc"
	// inviteTTL is an invite's life when the request names none; inviteMax caps it.
	inviteTTL = 7 * 24 * time.Hour
	inviteMax = 30 * 24 * time.Hour
	// A tester invite (read and nothing else, atlas/adr/0092) is a link that works once for
	// testerInviteTTL, and gives testerAccess from the join, when the request names none. An
	// admin may name more, up to inviteMax and grantMax.
	testerInviteTTL = 72 * time.Hour
	testerAccess    = 90 * 24 * time.Hour
	// commitWait bounds one entry's commit through the authority group.
	commitWait = 5 * time.Second
	// maxName caps a display name, in bytes of UTF-8 (RFC 0014, chunk d4).
	maxName = 64
	// maxEmail caps an invitee's email (RFC 5321's longest address).
	maxEmail = 254
)

// Writer commits a membership entry through the network's authority group
// (authority.Group.Add).
type Writer interface {
	Add(key crypto.Signer, d p2p.Draft, timeout time.Duration) ([]byte, error)
}

// Checkpointer appends a CA-signed checkpoint entry through the authority group
// (authority.Group.Checkpoint), and commits an entry a key kept off the gateway signed
// (authority.Group.CommitSigned): a checkpoint, or a delegation or rekey proof for a rekey.
type Checkpointer interface {
	Checkpoint(key crypto.Signer, timeout time.Duration) error
	CommitSigned(raw []byte, timeout time.Duration, kinds ...byte) error
}

var errInvite = status.Error(codes.Unauthenticated, "the invite is not valid: unknown, used, revoked or expired")

// PossessionText is what a new device key signs to become a credential (RFC 0014), through
// SHA-256: the tag, the network fingerprint, the nonce and the key as the log keeps it, its
// type byte first. A sign-in text never starts this way, so neither stands in for the other.
func PossessionText(fingerprint string, nonce, key []byte) []byte {
	fp, _ := hex.DecodeString(fingerprint)
	b := make([]byte, 0, len(PossessionContext)+len(fp)+len(nonce)+len(key))
	return append(append(append(append(b, PossessionContext...), fp...), nonce...), key...)
}

// joinID is the person id a join over the challenge nonce creates: known before the join,
// so a passkey's user.id can be that id's bytes. A challenge serves one join, so it names
// one person.
func joinID(nonce []byte) string {
	h := sha256.Sum256(append([]byte("ahto/person/v1\n"), nonce...))
	return hex.EncodeToString(h[:16])
}

// write commits d through the authority group, signed with the node's admin key, again
// while another entry wins the index, and answers the committed entry. The entry names
// who asked for it, by the credential key actor (nil for none), and note, which the log
// keeps for good (p2p.MaxNote). A refusal never quotes the entry.
func (s *Service) write(d p2p.Draft, actor []byte, note string) ([]byte, error) {
	if s.Writer == nil || s.Key == nil {
		return nil, status.Error(codes.FailedPrecondition, "this node does not write the membership log")
	}
	if actor != nil || note != "" {
		d.F = append(d.F, actor)
	}
	if note != "" {
		d.F = append(d.F, []byte(note))
	}
	var raw []byte
	var err error
	for range 3 {
		d.Time = uint64(s.now().Unix())
		if raw, err = s.Writer.Add(s.Key, d, commitWait); !errors.Is(err, p2p.ErrFork) && !errors.Is(err, p2p.ErrGap) {
			break
		}
	}
	var qe p2p.QuorumError
	switch {
	case err == nil:
		return raw, nil
	case errors.Is(err, p2p.ErrLastAdmin):
		return nil, errLastAdmin
	case errors.Is(err, p2p.ErrRateLimited):
		return nil, errRateLimited
	case errors.Is(err, p2p.ErrNeedsApproval):
		return nil, errNeedsApproval
	case errors.Is(err, p2p.ErrHolderFloor):
		return nil, errHolderFloor
	case errors.As(err, &qe):
		return nil, status.Error(codes.FailedPrecondition, string(qe))
	case errors.Is(err, p2p.ErrBadEntry):
		return nil, status.Error(codes.FailedPrecondition, "the membership log refused the entry")
	}
	return nil, status.Error(codes.Unavailable, "the authority group did not commit the entry; this node may not lead it")
}

// CreateInvite makes an invite to join with one role: a token of 256 random bits, shown
// in this answer only, whose hash the log keeps until one person joins with it or it
// expires. The gateway lets only an admin call it.
func (s *Service) CreateInvite(ctx context.Context, req *identityv1.CreateInviteRequest) (*identityv1.CreateInviteResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	roles, err := grantSet(req.GetRole(), req.GetGrants(), "an invite")
	if err != nil {
		return nil, err
	}
	if !p2p.Text(req.GetDisplayName(), maxName) {
		return nil, status.Errorf(codes.InvalidArgument, "a display name is at most %d bytes of UTF-8 with no control characters", maxName)
	}
	if em := req.GetInviteeEmail(); !p2p.Text(req.GetInviteeName(), maxName) || !p2p.Text(em, maxEmail) || em != "" && !strings.Contains(em, "@") {
		return nil, status.Errorf(codes.InvalidArgument, "invitee_name is at most %d bytes and invitee_email an address of at most %d, both text", maxName, maxEmail)
	}
	tester := readOnly(roles) // a tester: read and nothing else
	ttl := req.GetTtl().AsDuration()
	switch {
	case ttl < 0 || ttl > inviteMax:
		return nil, status.Errorf(codes.InvalidArgument, "an invite lives up to %v", inviteMax)
	case ttl == 0 && tester:
		ttl = testerInviteTTL
	case ttl == 0:
		ttl = inviteTTL
	}
	access := req.GetAccessTtl().AsDuration()
	if req.GetAccessTtl() == nil && tester {
		access = testerAccess // unset ends: a tester's access never lasts for ever by omission
	}
	if access != 0 {
		if access < 0 || access > grantMax || roles&RoleAdmin != 0 {
			return nil, status.Errorf(codes.InvalidArgument, "access_ttl is up to %v, and network.admin does not end", grantMax)
		}
	}
	// A node that does not read a grant's expiry would keep the role for ever, and one that does not
	// read the code flag would admit without it, so the log is fenced to the reader that does first,
	// once, as GrantRole does (atlas/rfc/0047, D9).
	if (access != 0 || req.GetRequireCode()) && s.log.Snapshot().Rotation().MinReader < p2p.ExpiryReader {
		if _, err := s.write(p2p.Draft{Kind: p2p.KindMinReader, Arg: p2p.ExpiryReader}, cur.cred, "needed by an invite whose roles end or that needs a code"); err != nil {
			return nil, err
		}
	}
	s.pruneInvites()
	var token [32]byte
	_, _ = rand.Read(token[:])
	h := sha256.Sum256(token[:])
	id := hex.EncodeToString(h[:])
	meta := inviteMeta{At: s.now().Unix(), Name: req.GetDisplayName(), IName: req.GetInviteeName(), IEmail: req.GetInviteeEmail()}
	var code string
	if req.GetRequireCode() {
		var salt, hash []byte
		var err error
		if code, salt, hash, err = newCode(); err != nil {
			return nil, status.Error(codes.Internal, "the invite's code could not be made")
		}
		meta.Salt, meta.Hash, meta.Left = hex.EncodeToString(salt), hex.EncodeToString(hash), codeTries
	}
	// The record comes first, so an invite is never in the log without its code; the log's own flag
	// makes a node with no record refuse it too. A log write that fails takes the record back.
	if err := s.invites.update(id, func(m *inviteMeta) bool { *m = meta; return true }); err != nil {
		return nil, status.Error(codes.Internal, "the invite's record could not be kept")
	}
	now := s.now()
	exp := now.Add(ttl).Unix()
	if _, err := s.write(p2p.Draft{Kind: p2p.KindInvite, Arg: p2p.InviteArgCode(roles, access, req.GetRequireCode()), Expires: uint64(exp), F: [][]byte{h[:], []byte(cur.person)}}, cur.cred, ""); err != nil {
		_ = s.invites.drop(id)
		return nil, err
	}
	inv, _ := s.log.Snapshot().Invite(h)
	tok := base64.RawURLEncoding.EncodeToString(token[:])
	return &identityv1.CreateInviteResponse{Invite: s.invitePB(inv), Token: tok, Link: s.inviteLink(ctx, tok), Code: code}, nil
}

// inviteLink is the link to send for token: <origin>/invite#<token>, the token in the
// fragment, which a browser never sends to a server. The origin is the caller's browser origin,
// else the one origin the gateway is configured for; with neither, the path alone.
func (s *Service) inviteLink(ctx context.Context, token string) string {
	origin := protocol.FromGateway(ctx, protocol.MDOrigin)
	if origin == "" && len(s.Origins) == 1 {
		origin = s.Origins[0]
	}
	return strings.TrimSuffix(origin, "/") + "/invite#" + token
}

// ListInvites is the network's invites, oldest first, open and used. The gateway lets
// only an admin call it.
func (s *Service) ListInvites(ctx context.Context, req *identityv1.ListInvitesRequest) (*identityv1.ListInvitesResponse, error) {
	if _, err := s.signedIn(ctx); err != nil {
		return nil, err
	}
	size, from, err := paging.Args(req, 50, 200)
	if err != nil {
		return nil, err
	}
	s.pruneInvites()
	all := s.log.Snapshot().Invites()
	resp := &identityv1.ListInvitesResponse{TotalSize: int64(len(all))}
	for _, inv := range paging.Slice(all, from, size) {
		resp.Invites = append(resp.Invites, s.invitePB(inv))
	}
	resp.NextPageToken = paging.Next(req, from, size, len(all))
	return resp, nil
}

// invitePhase is where an invite is in its life.
func invitePhase(inv p2p.Invite, m inviteMeta, now time.Time) identityv1.Invite_Phase {
	switch {
	case inv.UsedBy != "":
		return identityv1.Invite_PHASE_USED
	case m.Burned:
		return identityv1.Invite_PHASE_BURNED
	case inv.Revoked:
		return identityv1.Invite_PHASE_REVOKED
	case now.Unix() >= inv.Expires:
		return identityv1.Invite_PHASE_EXPIRED
	}
	return identityv1.Invite_PHASE_SENT
}

// phase is invitePhase, and for an open invite whose maker is no live admin now, which admits
// nobody then: resting while the maker is suspended, else revoked. It is asked again each time.
func (s *Service) phase(inv p2p.Invite, m inviteMeta, now time.Time) identityv1.Invite_Phase {
	ph := invitePhase(inv, m, now)
	if ph != identityv1.Invite_PHASE_SENT {
		return ph
	}
	snap := s.log.Snapshot()
	if liveAdmin(snap, inv.By) {
		return ph
	}
	if _, held := snap.Suspension(inv.By); held {
		return identityv1.Invite_PHASE_RESTING
	}
	return identityv1.Invite_PHASE_REVOKED
}

// closeInvites closes in the log the open invites person made, unless person is a live admin. phase
// refuses them already; the entry keeps them closed should the person be an admin again. Not for a
// suspension by itself: lifting it brings them back.
func (s *Service) closeInvites(person string) error {
	snap := s.log.Snapshot()
	if liveAdmin(snap, person) {
		return nil
	}
	now := s.now().Unix()
	for _, inv := range snap.Invites() {
		if inv.By != person || inv.UsedBy != "" || inv.Revoked || now >= inv.Expires {
			continue
		}
		if _, err := s.write(p2p.Draft{Kind: p2p.KindRevokeInvite, F: [][]byte{inv.Hash[:]}}, nil, "its maker is no admin now"); err != nil {
			return err
		}
	}
	return nil
}

// liveAdmin says whether a credential of person that counts now holds admin network-wide.
func liveAdmin(snap *p2p.Snapshot, person string) bool {
	for _, g := range snap.Credentials() {
		if g.Person == person && g.Roles&RoleAdmin != 0 {
			return true
		}
	}
	return false
}

// invitePB is an invite as the API shows it: active while it admits someone, revoked once
// an admin closed it, expired once it no longer admits anyone otherwise,
// used_by_person_id saying when that is because someone joined. phase and the fields after it
// say the same in more detail, with what this node keeps beside the log.
func (s *Service) invitePB(inv p2p.Invite) *identityv1.Invite {
	id := hex.EncodeToString(inv.Hash[:])
	m := s.invites.get(id)
	pb := &identityv1.Invite{
		Id: id, Role: rolePB(inv.Roles), Grants: grantNames(inv.Roles), CreatedByPersonId: inv.By,
		CreatedAt: timestamppb.New(time.Unix(inv.Created, 0)), ExpiresAt: timestamppb.New(time.Unix(inv.Expires, 0)),
		State: identityv1.State_STATE_ACTIVE, UsedByPersonId: inv.UsedBy,
		DisplayName: m.Name, InviteeName: m.IName, InviteeEmail: m.IEmail, CodeRequired: inv.Code, Phase: s.phase(inv, m, s.now()), UsedClient: m.Client,
	}
	if inv.Access != 0 {
		pb.AccessTtl = durationpb.New(time.Duration(inv.Access) * time.Second) //nolint:gosec // under 2^32 seconds
	}
	switch {
	case inv.Revoked, pb.Phase == identityv1.Invite_PHASE_REVOKED, pb.Phase == identityv1.Invite_PHASE_RESTING:
		pb.State = identityv1.State_STATE_REVOKED
	case inv.UsedBy != "" || s.now().Unix() >= inv.Expires:
		pb.State = identityv1.State_STATE_EXPIRED
	}
	if inv.UsedBy != "" {
		p := s.personPB(inv.UsedBy)
		pb.PersonState, pb.UsedAt = p.GetState(), p.GetCreatedAt()
		if inv.Access != 0 && pb.UsedAt != nil {
			pb.AccessExpiresAt = timestamppb.New(pb.UsedAt.AsTime().Add(time.Duration(inv.Access) * time.Second)) //nolint:gosec // as above
		}
	}
	return pb
}

// PeekInvite is what an invite link shows its holder, with no session: a state and the invite's
// public facts (the sender's name, what it gives, how long the access lasts, when the link ends).
// It does not spend the invite. The token is in the body, so no URL or log holds it; it is hashed
// here and looked up by the hash. The answer holds no token, code, person, address or email. It is
// limited per client address like a redemption, and a token is 256 bits, so neither guessing one
// nor walking the space finds an invite; an unknown or malformed token is the same NOT_FOUND. A dead
// link, tried once, is noted for the sender.
func (s *Service) PeekInvite(ctx context.Context, req *identityv1.PeekInviteRequest) (*identityv1.PeekInviteResponse, error) {
	if !s.on() {
		return nil, errOff
	}
	now := s.now()
	if err := s.inviteThrottled(ctx, "invite peeks", now); err != nil {
		return nil, err
	}
	errNone := status.Error(codes.NotFound, "no such invite")
	token, err := base64.RawURLEncoding.DecodeString(req.GetToken())
	if err != nil || len(token) != 32 {
		return nil, errNone
	}
	h := sha256.Sum256(token)
	inv, ok := s.log.Snapshot().Invite(h)
	if !ok {
		return nil, errNone
	}
	id := hex.EncodeToString(h[:])
	m := s.invites.get(id)
	phase := s.phase(inv, m, now)
	if phase != identityv1.Invite_PHASE_SENT && !m.Tried {
		s.inviteDead(id, inv.By, phase)
		_ = s.invites.update(id, func(m *inviteMeta) bool { m.Tried = true; return true })
	}
	if phase == identityv1.Invite_PHASE_SENT && inv.Code && m.Hash == "" {
		return nil, errCodeElsewhere // the node that made it holds the code's hash; this one cannot check it
	}
	resp := &identityv1.PeekInviteResponse{
		DisplayName: m.Name, ExpiresAt: timestamppb.New(time.Unix(inv.Expires, 0)),
		Role: rolePB(inv.Roles), Grants: grantNames(inv.Roles), ReadOnly: readOnly(inv.Roles),
	}
	switch phase {
	case identityv1.Invite_PHASE_USED:
		resp.State, resp.UsedDeviceKind = identityv1.PeekInviteResponse_STATE_USED, deviceKind(m.Client)
	case identityv1.Invite_PHASE_EXPIRED:
		resp.State = identityv1.PeekInviteResponse_STATE_EXPIRED
	case identityv1.Invite_PHASE_REVOKED, identityv1.Invite_PHASE_RESTING, identityv1.Invite_PHASE_BURNED: // the page does not say that somebody is suspended
		resp.State = identityv1.PeekInviteResponse_STATE_REVOKED
	case identityv1.Invite_PHASE_SENT:
		resp.State = identityv1.PeekInviteResponse_STATE_VALID
		if inv.Code {
			resp.State = identityv1.PeekInviteResponse_STATE_NEEDS_CODE
		}
	}
	if inv.Access != 0 {
		resp.AccessTtl = durationpb.New(time.Duration(inv.Access) * time.Second) //nolint:gosec // under 2^32 seconds
	}
	if resp.ReadOnly && s.TesterLimits.On() {
		resp.TesterRequestsPerSecond, resp.TesterCallsPerSecond = s.TesterLimits.Requests.PerSecond, s.TesterLimits.Calls.PerSecond
	}
	return resp, nil
}

// deviceKind is the coarse kind of client text: all an invite page says of who used a link.
func deviceKind(client string) string {
	switch {
	case client == "":
		return ""
	case strings.Contains(client, "iOS") || strings.Contains(client, "Android") || strings.Contains(client, "iPhone"):
		return "phone"
	case strings.Contains(client, "Mozilla") || strings.Contains(client, " on ") || strings.Contains(client, "Browser"):
		return "computer"
	}
	return "command line"
}

// inviteDead journals a try on an invite that no longer admits anyone (the audit event the sender's
// client shows): target is the invite's id, never its token, and the reason names the phase and
// the sender.
func (s *Service) inviteDead(id, by string, phase identityv1.Invite_Phase) {
	s.noteInvite("invite.refused", "", id, by, strings.ToLower(strings.TrimPrefix(phase.String(), "PHASE_")), "denied")
}

// noteInvite journals one event about an invite: what happened, to whom, on which invite (by
// its id), created by whom, and a short detail. Never the token or the code.
func (s *Service) noteInvite(action, person, id, by, detail, outcome string) {
	s.journal.note(s.now(), record{Action: action, Person: person, Target: id, Outcome: outcome, Reason: "created_by=" + by + " " + detail})
}

// AcceptInvite joins the network with an invite: one log entry creates the person, binds
// their device key, which proved possession over a challenge of this node, or their
// passkey, registered over one, and spends the invite; then it signs them in. The person
// id is joinID of that challenge, so a passkey's user.id can name it. The display name is
// checked (maxName, text) and not kept: the log is append-only and a name is personal
// data it could not erase.
func (s *Service) AcceptInvite(ctx context.Context, req *identityv1.AcceptInviteRequest) (*identityv1.AcceptInviteResponse, error) {
	if !s.on() {
		return nil, errOff
	}
	if !p2p.Text(req.GetDisplayName(), maxName) {
		return nil, status.Errorf(codes.InvalidArgument, "a display name is at most %d bytes of UTF-8 with no control characters", maxName)
	}
	now := s.now()
	if err := s.inviteThrottled(ctx, "invite redemptions", now); err != nil {
		return nil, err
	}
	fp, err := s.challenged(ctx, req.GetNonce(), now)
	if err != nil {
		return nil, err
	}
	nk, err := s.credential(ctx, fp, req.GetNonce(), req.GetCredential())
	if err != nil {
		return nil, err
	}
	token, err := base64.RawURLEncoding.DecodeString(req.GetToken())
	if err != nil || len(token) != 32 {
		return nil, errInvite
	}
	h := sha256.Sum256(token)
	id := hex.EncodeToString(h[:])
	inv, ok := s.log.Snapshot().Invite(h)
	if !ok {
		return nil, errInvite
	}
	if phase := s.phase(inv, s.invites.get(id), now); phase != identityv1.Invite_PHASE_SENT {
		if phase == identityv1.Invite_PHASE_BURNED && !inv.Revoked {
			_ = s.burn(id, inv.By, h) // an earlier burn did not commit: close the invite in the log too
		}
		if !s.invites.get(id).TriedJ { // a dead link is noted once, not on every try
			s.inviteDead(id, inv.By, phase)
			_ = s.invites.update(id, func(m *inviteMeta) bool { m.TriedJ = true; return true })
		}
		return nil, errInvite
	}
	release, err := s.redeemCode(id, inv.By, h, inv.Code, req.GetCode())
	if err != nil {
		return nil, err
	}
	if err := s.spend(req.GetNonce(), now); err != nil {
		release()
		return nil, err
	}
	person := joinID(req.GetNonce())
	if _, err := s.write(p2p.Draft{Kind: p2p.KindJoin, Arg: nk.flags, F: append([][]byte{h[:], []byte(person)}, nk.f...)}, nil, ""); err != nil {
		release()
		if status.Code(err) == codes.FailedPrecondition {
			return nil, status.Error(codes.FailedPrecondition, "the log refused the join: the invite was used meanwhile, or the key is a credential already")
		}
		return nil, err
	}
	key := nk.f[0]
	_ = s.counted(key, nk.count) // a lost first count only lets the next sign-in set it
	opened, err := s.open(ctx, person, key, now)
	if err != nil {
		return nil, err
	}
	// The code has done its work; the device is what the sender sees. A lost write only leaves both blank.
	_ = s.invites.update(id, func(m *inviteMeta) bool {
		m.Salt, m.Hash, m.Client, m.End = "", "", opened.GetClient(), now.Unix()
		return true
	})
	s.noteInvite("invite.used", person, id, inv.By, "", "ok")
	return &identityv1.AcceptInviteResponse{
		Person: s.personPB(person), Session: opened,
	}, nil
}

// errCodeElsewhere is the refusal of an invite that needs a code on a node that holds no hash of it:
// another gateway of the network, or this one after its record was lost. It fails closed.
var errCodeElsewhere = status.Error(codes.FailedPrecondition, "use the gateway that made this invite")

// redeemCode checks the code of an invite whose log entry says it needs one (needs). A node with no
// hash refuses it (errCodeElsewhere); a missing code is a mistake of the client and counts for nothing.
// Every other try takes one of codeTries under the lock before the code is compared, so parallel tries
// cannot all be compared, and a wrong one at none left, or the last, burns the invite: it is closed in
// the log too, so no node takes it. A right code is admitted only if the invite is not burned when it
// is re-checked under the lock; release hands the admission, and the try the right code took, back when the join then fails.
func (s *Service) redeemCode(id, by string, h [32]byte, needs bool, code string) (release func(), err error) {
	release = func() {}
	if !needs {
		return release, nil
	}
	if m := s.invites.get(id); m.Hash == "" && !m.Burned {
		return release, errCodeElsewhere
	}
	if code == "" {
		return release, status.Errorf(codes.InvalidArgument, "this invite needs its %d-digit code", codeDigits)
	}
	var mine inviteMeta
	var refused, burnNow bool
	if err := s.invites.update(id, func(m *inviteMeta) bool {
		switch {
		case m.Burned || m.Admit || m.Hash == "":
			refused = true
			return false
		case m.Left <= 0:
			m.Burned, m.Salt, m.Hash, m.End, burnNow = true, "", "", s.now().Unix(), true
			return true
		}
		m.Left--
		mine = *m
		return true
	}); err != nil {
		return release, status.Error(codes.Internal, "the invite's record could not be kept")
	}
	switch {
	case burnNow:
		return release, s.burnErr(id, by, h)
	case refused:
		return release, errInvite
	}
	if mine.matches(code) {
		if s.codePause != nil {
			s.codePause(false)
		}
		var ok bool
		if err := s.invites.update(id, func(m *inviteMeta) bool {
			if m.Burned || m.Admit {
				return false
			}
			m.Admit, ok = true, true
			return true
		}); err != nil || !ok {
			return release, errInvite
		}
		if s.codePause != nil {
			s.codePause(true)
		}
		// A join that then fails gives the admission back and the try the right code took: only wrong codes count.
		return func() {
			_ = s.invites.update(id, func(m *inviteMeta) bool {
				m.Admit = false
				if !m.Burned && m.Left < codeTries {
					m.Left++
				}
				return true
			})
		}, nil
	}
	var left int
	var burned bool
	if err := s.invites.update(id, func(m *inviteMeta) bool {
		if m.Burned || m.Admit {
			return false
		}
		left = m.Left
		if m.Left <= 0 {
			m.Burned, m.Salt, m.Hash, m.End, burned = true, "", "", s.now().Unix(), true
		}
		return true
	}); err != nil {
		return release, status.Error(codes.Internal, "the invite's record could not be kept")
	}
	if burned {
		return release, s.burnErr(id, by, h)
	}
	s.noteInvite("invite.code_wrong", "", id, by, fmt.Sprintf("left=%d", left), "denied")
	return release, status.Errorf(codes.Unauthenticated, "the code is wrong; %d tries left", left)
}

// burnErr burns the invite and answers what the caller of a burning try gets: errInvite, or the
// error that kept the burn from the log (the invite stays closed on this node and the next try
// writes it again).
func (s *Service) burnErr(id, by string, h [32]byte) error {
	if err := s.burn(id, by, h); err != nil {
		return err
	}
	return errInvite
}

// burn closes the invite in the log, so that every node refuses it, and journals it. It returns the
// error of the log write instead of dropping it: a burn is never only local.
func (s *Service) burn(id, by string, h [32]byte) error {
	if inv, ok := s.log.Snapshot().Invite(h); ok && inv.Revoked {
		return nil
	}
	if _, err := s.write(p2p.Draft{Kind: p2p.KindRevokeInvite, F: [][]byte{h[:]}}, nil, "the code was tried too often"); err != nil {
		return err
	}
	s.noteInvite("invite.burned", "", id, by, "", "denied")
	return nil
}

// inviteThrottled limits an invite call per client address: on a public node by the sign-in bucket
// (throttled), on any other node by a bucket of its own, so a guesser cannot press on an invite
// anywhere. Another node (loopback, a team) gets a roomier rate, since a crowd is not expected there.
func (s *Service) inviteThrottled(ctx context.Context, step string, now time.Time) error {
	if s.Public {
		return s.throttled(ctx, step, now)
	}
	if wait := s.invLimit.Take(step+"|"+protocol.FromGateway(ctx, protocol.MDAddr), now); wait > 0 {
		return status.Errorf(codes.ResourceExhausted, "too many %s; try again in %d seconds", step, int(wait.Seconds())+1)
	}
	return nil
}

// pruneInvites drops the records the node no longer needs: an invite that ended (used, revoked,
// burned or expired) inviteGrace ago, and one the log never got (a record whose log write was lost).
// The sender's name and the invitee's name and email do not outlive the invite by more than that.
func (s *Service) pruneInvites() {
	now := s.now()
	snap := s.log.Snapshot()
	if snap == nil {
		// The log is not read yet (a restart): without it every record would look like one the log
		// never got, so nothing is pruned until the next call.
		return
	}
	_ = s.invites.edit(func(m map[string]inviteMeta) bool {
		changed := false
		for id, r := range m {
			b, err := hex.DecodeString(id)
			inv, ok := p2p.Invite{}, false
			if err == nil && len(b) == sha256.Size {
				inv, ok = snap.Invite([32]byte(b))
			}
			if !ok {
				if now.Unix()-r.At > int64(orphanWait/time.Second) {
					delete(m, id)
					changed = true
				}
				continue
			}
			phase := invitePhase(inv, r, now)
			end := r.End
			switch {
			case phase == identityv1.Invite_PHASE_SENT:
				continue
			case phase == identityv1.Invite_PHASE_EXPIRED:
				end = inv.Expires
			case end == 0:
				r.End = now.Unix() // first seen ended: the grace counts from here
				m[id], changed = r, true
				continue
			}
			if now.Unix() >= end+int64(inviteGrace/time.Second) {
				delete(m, id)
				changed = true
			}
		}
		return changed
	})
}

// eraseInvites drops the records of the invites person joined with, when they are removed.
func (s *Service) eraseInvites(person string) {
	var ids []string
	for _, inv := range s.log.Snapshot().Invites() {
		if inv.UsedBy == person {
			ids = append(ids, hex.EncodeToString(inv.Hash[:]))
		}
	}
	if len(ids) > 0 {
		_ = s.invites.drop(ids...)
	}
}

// AddCredential binds one more device key or passkey to the caller, proved over a
// challenge of this node; a passkey's user.id is the caller's person id in bytes. The
// label is checked as a display name is and, like it, not kept. The entry names the
// session's credential as who asked.
func (s *Service) AddCredential(ctx context.Context, req *identityv1.AddCredentialRequest) (*identityv1.AddCredentialResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	now := s.now()
	if now.Unix()-cur.proved.Load() > int64(freshProof/time.Second) {
		return nil, status.Error(codes.Unauthenticated, "adding a credential needs a sign-in from the last five minutes: reauthenticate first")
	}
	nc := req.GetCredential()
	if !p2p.Text(nc.GetLabel(), maxName) {
		return nil, status.Errorf(codes.InvalidArgument, "a label is at most %d bytes of UTF-8 with no control characters", maxName)
	}
	fp, err := s.challenged(ctx, req.GetNonce(), now)
	if err != nil {
		return nil, err
	}
	nk, err := s.credential(ctx, fp, req.GetNonce(), nc)
	if err != nil {
		return nil, err
	}
	if err := s.spend(req.GetNonce(), now); err != nil {
		return nil, err
	}
	if _, err := s.write(p2p.Draft{Kind: p2p.KindCredential, Arg: nk.flags, F: append([][]byte{[]byte(cur.person)}, nk.f...)}, cur.cred, ""); err != nil {
		if status.Code(err) == codes.FailedPrecondition {
			return nil, status.Error(codes.FailedPrecondition, "the log refused the credential: the key or passkey is bound already")
		}
		return nil, err
	}
	key := nk.f[0]
	_ = s.counted(key, nk.count) // a lost first count only lets the next sign-in set it
	c := credentialPB(key, cur.person, nk.f[2])
	c.CreatedAt = timestamppb.New(now)
	return &identityv1.AddCredentialResponse{Credential: c}, nil
}

// ListCredentials is the live credentials, ordered by key: of person_id when it is set,
// else the whole network's for an admin and the caller's own for anyone else. The gateway
// lets only an admin name another person. The log keeps no label or times for a
// credential, so those stay empty.
func (s *Service) ListCredentials(ctx context.Context, req *identityv1.ListCredentialsRequest) (*identityv1.ListCredentialsResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	size, from, err := paging.Args(req, 50, 200)
	if err != nil {
		return nil, err
	}
	snap := s.log.Snapshot()
	person := req.GetPersonId()
	if g, _ := snap.Credential(cur.cred); person == "" && g.Roles&RoleAdmin == 0 {
		person = cur.person
	}
	var all []credential
	for k, g := range snap.Credentials() {
		if person == "" || g.Person == person {
			all = append(all, credential{key: k, person: g.Person})
		}
	}
	slices.SortFunc(all, func(a, b credential) int { return strings.Compare(a.key, b.key) })
	page := paging.Slice(all, from, size)
	aaguid := make(map[string][]byte, len(page))
	for _, p := range snap.Passkeys() {
		aaguid[p.Key] = p.AAGUID[:]
	}
	resp := &identityv1.ListCredentialsResponse{TotalSize: int64(len(all)), NextPageToken: paging.Next(req, from, size, len(all))}
	for _, c := range page {
		resp.Credentials = append(resp.Credentials, credentialPB([]byte(c.key), c.person, aaguid[c.key]))
	}
	return resp, nil
}

// credential is a live credential key and the person it binds.
type credential struct{ key, person string }

// credentialPB is the answer for a live credential key bound to person; a passkey has its
// 16-byte AAGUID, a device key nil.
func credentialPB(key []byte, person string, aaguid []byte) *identityv1.Credential {
	c := &identityv1.Credential{
		Id: hex.EncodeToString(key), PersonId: person, Kind: identityv1.Credential_KIND_DEVICE_KEY,
		KeyType: identityv1.KeyType(key[0]), Fingerprint: hex.EncodeToString(key), State: identityv1.State_STATE_ACTIVE,
	}
	if aaguid != nil {
		c.Kind, c.Aaguid = identityv1.Credential_KIND_PASSKEY, uuid.UUID(aaguid).String()
	}
	return c
}

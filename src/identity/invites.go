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
		// A node that does not read a grant's expiry would keep the role for ever, so the log is
		// fenced to the reader that does first, once, as GrantRole does (atlas/rfc/0047, D9).
		if s.log.Snapshot().Rotation().MinReader < p2p.ExpiryReader {
			if _, err := s.write(p2p.Draft{Kind: p2p.KindMinReader, Arg: p2p.ExpiryReader}, cur.cred, "needed by an invite whose roles end"); err != nil {
				return nil, err
			}
		}
	}
	var token [32]byte
	_, _ = rand.Read(token[:])
	h := sha256.Sum256(token[:])
	id := hex.EncodeToString(h[:])
	meta := inviteMeta{Name: req.GetDisplayName(), IName: req.GetInviteeName(), IEmail: req.GetInviteeEmail()}
	var code string
	if req.GetRequireCode() {
		var salt, hash []byte
		var err error
		if code, salt, hash, err = newCode(); err != nil {
			return nil, status.Error(codes.Internal, "the invite's code could not be made")
		}
		meta.Needs, meta.Salt, meta.Hash, meta.Left = true, hex.EncodeToString(salt), hex.EncodeToString(hash), codeTries
	}
	// The record comes first: an invite that is in the log without its code would admit without it.
	if err := s.invites.update(id, func(m *inviteMeta) bool { *m = meta; return true }); err != nil {
		return nil, status.Error(codes.Internal, "the invite's record could not be kept")
	}
	now := s.now()
	exp := now.Add(ttl).Unix()
	if _, err := s.write(p2p.Draft{Kind: p2p.KindInvite, Arg: p2p.InviteArg(roles, access), Expires: uint64(exp), F: [][]byte{h[:], []byte(cur.person)}}, cur.cred, ""); err != nil {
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
		DisplayName: m.Name, InviteeName: m.IName, InviteeEmail: m.IEmail, CodeRequired: m.Needs, Phase: invitePhase(inv, m, s.now()), UsedClient: m.Client,
	}
	if inv.Access != 0 {
		pb.AccessTtl = durationpb.New(time.Duration(inv.Access) * time.Second) //nolint:gosec // under 2^32 seconds
	}
	switch {
	case inv.Revoked:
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
	if err := s.throttled(ctx, "invite peeks", now); err != nil {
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
	phase := invitePhase(inv, m, now)
	if phase != identityv1.Invite_PHASE_SENT && !m.Tried {
		s.inviteDead(id, inv.By, phase)
		_ = s.invites.update(id, func(m *inviteMeta) bool { m.Tried = true; return true })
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
	case identityv1.Invite_PHASE_REVOKED, identityv1.Invite_PHASE_BURNED:
		resp.State = identityv1.PeekInviteResponse_STATE_REVOKED
	case identityv1.Invite_PHASE_SENT:
		resp.State = identityv1.PeekInviteResponse_STATE_VALID
		if m.Needs {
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
	if err := s.throttled(ctx, "invite redemptions", now); err != nil {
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
	if phase := invitePhase(inv, s.invites.get(id), now); phase != identityv1.Invite_PHASE_SENT {
		s.inviteDead(id, inv.By, phase)
		return nil, errInvite
	}
	if err := s.redeemCode(id, inv.By, h, req.GetCode()); err != nil {
		return nil, err
	}
	if err := s.spend(req.GetNonce(), now); err != nil {
		return nil, err
	}
	person := joinID(req.GetNonce())
	if _, err := s.write(p2p.Draft{Kind: p2p.KindJoin, Arg: nk.flags, F: append([][]byte{h[:], []byte(person)}, nk.f...)}, nil, ""); err != nil {
		if status.Code(err) == codes.FailedPrecondition {
			return nil, status.Error(codes.FailedPrecondition, "the log refused the join: the invite was used meanwhile, or the key is a credential already")
		}
		return nil, err
	}
	key := nk.f[0]
	_ = s.counted(key, nk.count) // a lost first count only lets the next sign-in set it
	n, err := s.open(ctx, person, key, now)
	if err != nil {
		return nil, err
	}
	// The code has done its work; the device is what the sender sees. A lost write only leaves both blank.
	_ = s.invites.update(id, func(m *inviteMeta) bool { m.Salt, m.Hash, m.Client = "", "", n.client; return true })
	s.noteInvite("invite.used", person, id, inv.By, "", "ok")
	return &identityv1.AcceptInviteResponse{
		Person: s.personPB(person), Session: s.sessionPB(n, true),
	}, nil
}

// redeemCode checks the code of an invite that has one. A missing code is a mistake of the client
// and counts for nothing. A wrong one counts toward codeTries, and the last burns the invite: it
// is closed in the log too, so no node takes it, and it never admits again. Only the hash is read.
func (s *Service) redeemCode(id, by string, h [32]byte, code string) error {
	m := s.invites.get(id)
	if m.Hash == "" {
		return nil
	}
	if code == "" {
		return status.Errorf(codes.InvalidArgument, "this invite needs its %d-digit code", codeDigits)
	}
	if m.matches(code) {
		return nil
	}
	var left int
	var burned bool
	if err := s.invites.update(id, func(m *inviteMeta) bool {
		if m.Hash == "" || m.Burned {
			return false
		}
		if m.Left--; m.Left <= 0 {
			m.Burned, m.Salt, m.Hash = true, "", ""
		}
		left, burned = m.Left, m.Burned
		return true
	}); err != nil {
		return status.Error(codes.Internal, "the invite's record could not be kept")
	}
	if !burned {
		s.noteInvite("invite.code_wrong", "", id, by, fmt.Sprintf("left=%d", left), "denied")
		return status.Errorf(codes.Unauthenticated, "the code is wrong; %d tries left", left)
	}
	_, _ = s.write(p2p.Draft{Kind: p2p.KindRevokeInvite, F: [][]byte{h[:]}}, nil, "the code was tried too often")
	s.noteInvite("invite.burned", "", id, by, "", "denied")
	return errInvite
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

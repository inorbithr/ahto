package identity

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"time"

	"github.com/0x19/ahto/src/internal/paging"
	"github.com/0x19/ahto/src/p2p"
	identityv1 "github.com/0x19/ahto/src/pb/ahto/identity/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	// PossessionContext opens the text a new device key signs to prove it holds its key.
	PossessionContext = "ahto-poc"
	// inviteTTL is an invite's life when the request names none; inviteMax caps it.
	inviteTTL = 7 * 24 * time.Hour
	inviteMax = 30 * 24 * time.Hour
	// commitWait bounds one entry's commit through the authority group.
	commitWait = 5 * time.Second
	// maxName caps a display name, in bytes of UTF-8 (RFC 0014, chunk d4).
	maxName = 64
)

// Writer commits a membership entry through the network's authority group
// (authority.Group.Add).
type Writer interface {
	Add(key crypto.Signer, d p2p.Draft, timeout time.Duration) ([]byte, error)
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
	roles, ok := roleBits(req.GetRole())
	if !ok {
		return nil, status.Error(codes.InvalidArgument, "an invite names the role admin or member")
	}
	ttl := req.GetTtl().AsDuration()
	switch {
	case ttl < 0 || ttl > inviteMax:
		return nil, status.Errorf(codes.InvalidArgument, "an invite lives up to %v", inviteMax)
	case ttl == 0:
		ttl = inviteTTL
	}
	var token [32]byte
	_, _ = rand.Read(token[:])
	h := sha256.Sum256(token[:])
	now := s.now()
	exp := now.Add(ttl).Unix()
	if _, err := s.write(p2p.Draft{Kind: p2p.KindInvite, Arg: uint64(roles), Expires: uint64(exp), F: [][]byte{h[:], []byte(cur.person)}}, cur.cred, ""); err != nil {
		return nil, err
	}
	inv, _ := s.log.Snapshot().Invite(h)
	return &identityv1.CreateInviteResponse{Invite: s.invitePB(inv), Token: base64.RawURLEncoding.EncodeToString(token[:])}, nil
}

// ListInvites is the network's invites, oldest first, open and used. The gateway lets
// only an admin call it.
func (s *Service) ListInvites(ctx context.Context, req *identityv1.ListInvitesRequest) (*identityv1.ListInvitesResponse, error) {
	if _, err := s.signedIn(ctx); err != nil {
		return nil, err
	}
	size, from, err := paging.Args(req.GetPageSize(), req.GetPageToken(), 50, 200)
	if err != nil {
		return nil, err
	}
	all := s.log.Snapshot().Invites()
	resp := &identityv1.ListInvitesResponse{TotalSize: int64(len(all))}
	for _, inv := range paging.Slice(all, from, size) {
		resp.Invites = append(resp.Invites, s.invitePB(inv))
	}
	resp.NextPageToken = paging.Next(from, size, len(all))
	return resp, nil
}

// invitePB is an invite as the API shows it: active while it admits someone, revoked once
// an admin closed it, expired once it no longer admits anyone otherwise,
// used_by_person_id saying when that is because someone joined.
func (s *Service) invitePB(inv p2p.Invite) *identityv1.Invite {
	pb := &identityv1.Invite{
		Id: hex.EncodeToString(inv.Hash[:]), Role: rolePB(inv.Roles), CreatedByPersonId: inv.By,
		CreatedAt: timestamppb.New(time.Unix(inv.Created, 0)), ExpiresAt: timestamppb.New(time.Unix(inv.Expires, 0)),
		State: identityv1.State_STATE_ACTIVE, UsedByPersonId: inv.UsedBy,
	}
	switch {
	case inv.Revoked:
		pb.State = identityv1.State_STATE_REVOKED
	case inv.UsedBy != "" || s.now().Unix() >= inv.Expires:
		pb.State = identityv1.State_STATE_EXPIRED
	}
	return pb
}

// AcceptInvite joins the network with an invite: one log entry creates the person, binds
// their device key, which proved possession over a challenge of this node, and spends the
// invite; then it signs them in. The display name is checked (maxName, text) and not
// kept: the log is append-only and a name is personal data it could not erase.
func (s *Service) AcceptInvite(ctx context.Context, req *identityv1.AcceptInviteRequest) (*identityv1.AcceptInviteResponse, error) {
	if !s.on() {
		return nil, errOff
	}
	if !p2p.Text(req.GetDisplayName(), maxName) {
		return nil, status.Errorf(codes.InvalidArgument, "a display name is at most %d bytes of UTF-8 with no control characters", maxName)
	}
	now := s.now()
	fp, err := s.challenged(ctx, req.GetNonce(), now)
	if err != nil {
		return nil, err
	}
	dk := req.GetCredential().GetDeviceKey()
	switch {
	case req.GetCredential().GetPasskey() != nil:
		return nil, status.Error(codes.Unimplemented, "passkey registration is not served yet")
	case dk == nil:
		return nil, status.Error(codes.InvalidArgument, "an invite is accepted with a device key")
	case dk.GetTransportRole() != identityv1.TransportRole_TRANSPORT_ROLE_UNSPECIFIED:
		return nil, status.Error(codes.Unimplemented, "an invite admits a person, not a node of the network")
	case dk.GetKeyType() != identityv1.KeyType_KEY_TYPE_ED25519 && dk.GetKeyType() != identityv1.KeyType_KEY_TYPE_P256:
		return nil, status.Error(codes.InvalidArgument, "the key type is ed25519 or P-256")
	}
	key := append([]byte{byte(dk.GetKeyType())}, dk.GetPublicKey()...)
	digest := sha256.Sum256(PossessionText(fp, req.GetNonce(), key))
	if !p2p.VerifyKey(key, digest[:], dk.GetSignature()) {
		return nil, status.Error(codes.Unauthenticated, "the signature does not prove this key over the challenge")
	}
	token, err := base64.RawURLEncoding.DecodeString(req.GetToken())
	if err != nil || len(token) != 32 {
		return nil, errInvite
	}
	h := sha256.Sum256(token)
	if inv, ok := s.log.Snapshot().Invite(h); !ok || inv.UsedBy != "" || inv.Revoked || now.Unix() >= inv.Expires {
		return nil, errInvite
	}
	if err := s.spend(req.GetNonce(), now); err != nil {
		return nil, err
	}
	var id [16]byte
	_, _ = rand.Read(id[:])
	person := hex.EncodeToString(id[:])
	if _, err := s.write(p2p.Draft{Kind: p2p.KindJoin, F: [][]byte{h[:], []byte(person), key, nil, nil}}, nil, ""); err != nil {
		if status.Code(err) == codes.FailedPrecondition {
			return nil, status.Error(codes.FailedPrecondition, "the log refused the join: the invite was used meanwhile, or the key is a credential already")
		}
		return nil, err
	}
	n, err := s.open(ctx, person, key, now)
	if err != nil {
		return nil, err
	}
	return &identityv1.AcceptInviteResponse{
		Person: &identityv1.Person{Id: person, State: identityv1.State_STATE_ACTIVE}, Session: s.sessionPB(n, true),
	}, nil
}

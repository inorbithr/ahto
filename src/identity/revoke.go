package identity

import (
	"bytes"
	"context"
	"encoding/hex"
	"unicode"
	"unicode/utf8"

	"github.com/0x19/ahto/src/p2p"
	identityv1 "github.com/0x19/ahto/src/pb/ahto/identity/v1"
	"github.com/libp2p/go-libp2p/core/peer"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// text reports whether v is short free text a person typed: at most limit bytes of valid
// UTF-8 with no control characters.
func text(v string, limit int) bool {
	if len(v) > limit || !utf8.ValidString(v) {
		return false
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// Revoke ends a person, a credential, a workload or an open invite. A revoked person's or
// credential's sessions end at their next call. The reason is kept in the log for good, so
// it carries no names or personal data, and is at most p2p.MaxNote bytes. Revoking the
// last admin is refused. The gateway lets only an admin call it.
func (s *Service) Revoke(ctx context.Context, req *identityv1.RevokeRequest) (*identityv1.RevokeResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	if !text(req.GetReason(), p2p.MaxNote) {
		return nil, status.Errorf(codes.InvalidArgument, "a reason is at most %d bytes of text with no control characters", p2p.MaxNote)
	}
	d, err := s.revoke(req)
	if err != nil {
		return nil, err
	}
	raw, err := s.write(d, cur.cred, req.GetReason())
	if err != nil {
		return nil, err
	}
	e, err := p2p.ParseV2(raw)
	if err != nil {
		return nil, status.Error(codes.Internal, "the committed entry does not parse")
	}
	return &identityv1.RevokeResponse{Seq: e.Index}, nil
}

// revoke is the entry that ends req's target: for a principal, a revoke naming the entry
// that admitted it.
func (s *Service) revoke(req *identityv1.RevokeRequest) (p2p.Draft, error) {
	snap := s.log.Snapshot()
	var kind byte
	var id []byte
	var match func(e p2p.EntryV2) bool
	switch t := req.GetTarget().(type) {
	case *identityv1.RevokeRequest_PersonId:
		id, kind = []byte(t.PersonId), p2p.KindRevokePerson
		if lastAdmin(snap, t.PersonId, "") {
			return p2p.Draft{}, errLastAdmin
		}
		match = func(e p2p.EntryV2) bool {
			return e.Kind == p2p.KindPerson && bytes.Equal(e.F[0], id) || e.Kind == p2p.KindJoin && bytes.Equal(e.F[1], id)
		}
	case *identityv1.RevokeRequest_CredentialId:
		id, _ = hex.DecodeString(t.CredentialId)
		kind = p2p.KindRevokeCredential
		if lastAdmin(snap, "", string(id)) {
			return p2p.Draft{}, errLastAdmin
		}
		match = func(e p2p.EntryV2) bool {
			return e.Kind == p2p.KindCredential && bytes.Equal(e.F[1], id) || e.Kind == p2p.KindJoin && bytes.Equal(e.F[2], id)
		}
	case *identityv1.RevokeRequest_WorkloadId:
		pid, err := peer.Decode(t.WorkloadId)
		if err != nil {
			return p2p.Draft{}, status.Error(codes.InvalidArgument, "a workload id is a peer id")
		}
		id, kind = []byte(pid), p2p.KindRevokeNode
		match = func(e p2p.EntryV2) bool { return e.Kind == p2p.KindAdmit && bytes.Equal(e.F[0], id) }
	case *identityv1.RevokeRequest_InviteId:
		h, err := hex.DecodeString(t.InviteId)
		if err != nil || len(h) != 32 {
			return p2p.Draft{}, status.Error(codes.InvalidArgument, "an invite id is the hex SHA-256 of its token")
		}
		switch inv, ok := snap.Invite([32]byte(h)); {
		case !ok:
			return p2p.Draft{}, status.Error(codes.NotFound, "no such invite")
		case inv.UsedBy != "" || inv.Revoked:
			return p2p.Draft{}, status.Error(codes.FailedPrecondition, "the invite is used or revoked already")
		}
		return p2p.Draft{Kind: p2p.KindRevokeInvite, F: [][]byte{h}}, nil
	default:
		return p2p.Draft{}, status.Error(codes.InvalidArgument, "a revoke names a person, a credential, a workload or an invite")
	}
	_, h, ok := s.find(func(e p2p.EntryV2, _ [32]byte) bool { return len(id) > 0 && match(e) })
	if !ok {
		return p2p.Draft{}, status.Error(codes.NotFound, "no such principal")
	}
	return p2p.Draft{Kind: kind, F: [][]byte{id, h[:]}}, nil
}

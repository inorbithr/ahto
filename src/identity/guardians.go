package identity

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Guardian quorum requests (RFC 0014, "Recovery"). These handlers check what a caller sent
// and write the entry; the log decides every rule when it applies it (p2p/quorum.go), so a
// refusal there reaches the caller as FailedPrecondition with the log's reason.

// ListGuardians answers the guardians in force, their threshold, the last rehearsal and the
// quorum requests still open; one that has expired at this server's clock is left out, as
// the log drops it with the next quorum entry. The gateway lets only an admin
// call it.
func (s *Service) ListGuardians(ctx context.Context, _ *identityv1.ListGuardiansRequest) (*identityv1.ListGuardiansResponse, error) {
	if _, err := s.signedIn(ctx); err != nil {
		return nil, err
	}
	snap := s.log.Snapshot()
	keys, k := snap.Guardians()
	rec := snap.Recovery()
	resp := &identityv1.ListGuardiansResponse{Threshold: int32(k), LastRehearsalAt: unix(rec.Rehearsed)} //nolint:gosec // k <= 32
	for i := range len(keys) / ed25519.PublicKeySize {
		key := keys[i*ed25519.PublicKeySize : (i+1)*ed25519.PublicKeySize]
		g := &identityv1.Guardian{KeyType: identityv1.KeyType_KEY_TYPE_ED25519, PublicKey: bytes.Clone(key), Fingerprint: guardianID(key)}
		if i < len(rec.Labels) {
			g.Label = rec.Labels[i]
		}
		if i < len(rec.SignedAt) {
			g.LastSignedAt = unix(rec.SignedAt[i])
		}
		resp.Guardians = append(resp.Guardians, g)
	}
	for _, q := range rec.Open {
		if s.now().Unix() >= q.Expires {
			continue
		}
		resp.OpenRequests = append(resp.OpenRequests, s.request(q, k))
	}
	if q, ok := snap.Rekey(s.now().Unix()); ok {
		resp.OpenRequests = append(resp.OpenRequests, s.request(q, k))
	}
	return resp, nil
}

// SetGuardians proposes a new guardian set and threshold. Nothing changes until k of the
// guardians in force sign the request. The gateway lets only an admin call it.
func (s *Service) SetGuardians(ctx context.Context, req *identityv1.SetGuardiansRequest) (*identityv1.SetGuardiansResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	var keys []byte
	var labels []string
	named := false
	for _, g := range req.GetGuardians() {
		if g.GetKeyType() != identityv1.KeyType_KEY_TYPE_ED25519 || len(g.GetPublicKey()) != ed25519.PublicKeySize {
			return nil, status.Error(codes.InvalidArgument, "a guardian is an Ed25519 key of 32 bytes")
		}
		if !p2p.Text(g.GetLabel(), p2p.MaxLabel) {
			return nil, status.Errorf(codes.InvalidArgument, "a guardian's label is at most %d bytes of text", p2p.MaxLabel)
		}
		keys = append(keys, g.GetPublicKey()...)
		labels = append(labels, g.GetLabel())
		named = named || g.GetLabel() != ""
	}
	k := uint64(max(req.GetThreshold(), 0))
	if err := p2p.CheckNewGuardians(keys, k); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if !named {
		labels = nil
	}
	r, err := s.propose(cur, p2p.Quorum{Kind: p2p.KindGuardians, Keys: keys, K: int(k), Labels: labels}) //nolint:gosec // k <= 32
	if err != nil {
		return nil, err
	}
	return &identityv1.SetGuardiansResponse{Request: r}, nil
}

// StartRecoveryRehearsal has the guardians sign a throwaway successor: one fresh Ed25519
// key whose private half is dropped at once, so the rehearsal proves k guardians can sign
// and can never be used to recover anything. It records its time at k and changes nothing
// else. The gateway lets only an admin call it.
func (s *Service) StartRecoveryRehearsal(ctx context.Context, _ *identityv1.StartRecoveryRehearsalRequest) (*identityv1.StartRecoveryRehearsalResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "no throwaway key")
	}
	r, err := s.propose(cur, p2p.Quorum{Kind: p2p.KindRehearsal, Keys: pub, K: 1})
	if err != nil {
		return nil, err
	}
	return &identityv1.StartRecoveryRehearsalResponse{Request: r}, nil
}

// CheckpointLog appends one CA-signed checkpoint entry to the membership log now. On a node
// that holds the CA key (authority.checkpoint_every) it signs one itself. With draft set it
// answers the unsigned entry instead, and with signed set it commits the entry the CA signed
// from such a draft on another machine, so the CA key never sits on a gateway; those two need
// no CA key. The group's leader commits it; asked again while another entry takes its index.
// The gateway lets only an admin call it.
func (s *Service) CheckpointLog(ctx context.Context, req *identityv1.CheckpointLogRequest) (*identityv1.CheckpointLogResponse, error) {
	if _, err := s.signedIn(ctx); err != nil {
		return nil, err
	}
	if req.GetDraft() && len(req.GetSigned()) > 0 {
		return nil, status.Error(codes.InvalidArgument, "ask for a draft or hand in a signed entry, not both")
	}
	if s.Checkpoints == nil {
		return nil, status.Error(codes.FailedPrecondition, "this node is not a member of the authority group")
	}
	switch {
	case req.GetDraft():
		d, err := s.log.CheckpointUnsigned()
		if err != nil {
			return nil, status.Error(codes.FailedPrecondition, err.Error())
		}
		return &identityv1.CheckpointLogResponse{Entries: s.log.Len(), Draft: d}, nil
	case len(req.GetSigned()) > 0:
		if err := s.Checkpoints.CommitSigned(req.GetSigned(), commitWait, p2p.KindCheckpoint); err != nil {
			return nil, checkpointErr(err)
		}
		return &identityv1.CheckpointLogResponse{Entries: s.log.Len()}, nil
	case s.CA == nil:
		return nil, status.Error(codes.FailedPrecondition, "this node does not hold the CA key; set authority.checkpoint_every and run it where the CA key is, or use --draft and --submit")
	}
	var err error
	for range 3 {
		if err = s.Checkpoints.Checkpoint(s.CA, commitWait); !errors.Is(err, p2p.ErrFork) && !errors.Is(err, p2p.ErrGap) {
			break
		}
	}
	if err != nil {
		return nil, status.Error(codes.Unavailable, "the authority group did not commit the checkpoint; this node may not lead it")
	}
	return &identityv1.CheckpointLogResponse{Entries: s.log.Len()}, nil
}

// checkpointErr maps a refused signed checkpoint to its code: a stale draft, a bad entry,
// or a group that did not commit.
func checkpointErr(err error) error {
	switch {
	case errors.Is(err, p2p.ErrFork), errors.Is(err, p2p.ErrGap):
		return status.Error(codes.FailedPrecondition, "another entry took the draft's place; take a new draft and sign it again")
	case errors.Is(err, p2p.ErrBadEntry):
		return status.Error(codes.InvalidArgument, err.Error())
	}
	return status.Error(codes.Unavailable, "the authority group did not commit the checkpoint; this node may not lead it")
}

// SignQuorumRequest hands in one guardian's signature over a request's payload. The log
// takes it only from a guardian in force who has not signed that request, over that
// request's payload for this network, before it expires; the k-th applies the request. Any
// signed-in caller may hand one in: the signature is the authority.
func (s *Service) SignQuorumRequest(ctx context.Context, req *identityv1.SignQuorumRequestRequest) (*identityv1.SignQuorumRequestResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	id, err := hex.DecodeString(req.GetId())
	if err != nil || len(id) != sha256.Size {
		return nil, status.Error(codes.InvalidArgument, "a quorum request's id is 64 hex digits")
	}
	fp, err := hex.DecodeString(req.GetFingerprint())
	if err != nil || len(fp) != 1+ed25519.PublicKeySize || fp[0] != p2p.KeyEd25519 {
		return nil, status.Error(codes.InvalidArgument, "a guardian's fingerprint is its tagged Ed25519 key in hex")
	}
	if len(req.GetSignature()) != ed25519.SignatureSize {
		return nil, status.Error(codes.InvalidArgument, "a guardian's signature is 64 bytes")
	}
	snap := s.log.Snapshot()
	_, k := snap.Guardians()
	q, ok := s.openReq(snap, id)
	if !ok {
		return nil, status.Error(codes.FailedPrecondition, "no open quorum request by that id")
	}
	if _, err := s.write(p2p.Draft{Kind: p2p.KindQuorumSign, F: [][]byte{id, fp[1:], req.GetSignature()}}, cur.cred, ""); err != nil {
		return nil, err
	}
	q.Signers = append(slices.Clip(q.Signers), fp[1:]...)
	r := s.request(q, k)
	if !s.held(q.ID) {
		r.State, r.Error = s.outcome(q, snap.Recovery().Rehearsed)
	}
	return &identityv1.SignQuorumRequestResponse{Request: r}, nil
}

// outcome says what became of request q, which the log no longer holds, after the
// signature that was meant to complete it: done when its effect is in the log (the set and
// threshold it proposed, or a rehearsal newer than rehearsed), else failed because another
// change voided it first.
func (s *Service) outcome(q p2p.Quorum, rehearsed int64) (identityv1.QuorumRequest_State, string) {
	snap := s.log.Snapshot()
	keys, k := snap.Guardians()
	switch {
	case q.Kind == p2p.KindRekey && bytes.Equal(snap.Rotation().CA, q.Keys):
		return identityv1.QuorumRequest_STATE_DONE, ""
	case q.Kind == p2p.KindRehearsal && snap.Recovery().Rehearsed > rehearsed,
		q.Kind == p2p.KindGuardians && bytes.Equal(keys, q.Keys) && k == q.K:
		return identityv1.QuorumRequest_STATE_DONE, ""
	}
	return identityv1.QuorumRequest_STATE_FAILED, "another change applied first and voided this request"
}

// CancelQuorumRequest drops an open request and frees its slot. The gateway lets only an
// admin call it; the log checks the request is open.
func (s *Service) CancelQuorumRequest(ctx context.Context, req *identityv1.CancelQuorumRequestRequest) (*identityv1.CancelQuorumRequestResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	id, err := hex.DecodeString(req.GetId())
	if err != nil || len(id) != sha256.Size {
		return nil, status.Error(codes.InvalidArgument, "a quorum request's id is 64 hex digits")
	}
	snap := s.log.Snapshot()
	_, k := snap.Guardians()
	q, ok := s.openReq(snap, id)
	if !ok {
		return nil, status.Error(codes.FailedPrecondition, "no open quorum request by that id")
	}
	if _, err := s.write(p2p.Draft{Kind: p2p.KindQuorumCancel, F: [][]byte{id}}, cur.cred, ""); err != nil {
		return nil, err
	}
	r := s.request(q, k)
	r.State = identityv1.QuorumRequest_STATE_CANCELLED
	return &identityv1.CancelQuorumRequestResponse{Request: r}, nil
}

// propose writes q as a new request, expiring MaxQuorumAge from now, and answers it.
func (s *Service) propose(cur *session, q p2p.Quorum) (*identityv1.QuorumRequest, error) {
	q.Expires = s.now().Add(p2p.MaxQuorumAge).Unix()
	raw, err := s.write(p2p.Draft{
		Kind: q.Kind, Arg: uint64(q.K), Expires: uint64(q.Expires), //nolint:gosec // k <= 32, a future time
		F: [][]byte{q.Keys, []byte(strings.Join(q.Labels, "\n"))},
	}, cur.cred, "")
	if err != nil {
		return nil, err
	}
	q.ID = sha256.Sum256(raw)
	_, k := s.log.Snapshot().Guardians()
	r := s.request(q, k)
	if !s.held(q.ID) {
		r.State, r.Error = identityv1.QuorumRequest_STATE_FAILED, "a guardian change applied as it was opened and voided it"
	}
	return r, nil
}

// held reports whether the log still holds the request id.
func (s *Service) held(id [32]byte) bool {
	_, ok := s.openReq(s.log.Snapshot(), id[:])
	return ok
}

// openReq is the open request id names in snap: one of the guardian requests, or the CA rekey
// that has its own slot.
func (s *Service) openReq(snap *p2p.Snapshot, id []byte) (p2p.Quorum, bool) {
	if i := slices.IndexFunc(snap.Recovery().Open, func(q p2p.Quorum) bool { return string(q.ID[:]) == string(id) }); i >= 0 {
		return snap.Recovery().Open[i], true
	}
	if q, ok := snap.Rekey(s.now().Unix()); ok && string(q.ID[:]) == string(id) {
		return q, true
	}
	return p2p.Quorum{}, false
}

// request is q as the API shows it, k signatures of the set in force needed.
func (s *Service) request(q p2p.Quorum, k int) *identityv1.QuorumRequest {
	r := &identityv1.QuorumRequest{
		Id: hex.EncodeToString(q.ID[:]), Kind: identityv1.QuorumRequest_KIND_GUARDIAN_CHANGE, Payload: q.Payload(s.log.Network()),
		Threshold: int32(k), State: identityv1.QuorumRequest_STATE_OPEN, ExpiresAt: unix(q.Expires), //nolint:gosec // k <= 32
	}
	switch q.Kind {
	case p2p.KindRehearsal:
		r.Kind = identityv1.QuorumRequest_KIND_REHEARSAL
	case p2p.KindRekey:
		r.Kind, r.Proved = identityv1.QuorumRequest_KIND_CA_REKEY, q.Proof
	}
	for i := 0; i < len(q.Signers); i += ed25519.PublicKeySize {
		r.Signers = append(r.Signers, guardianID(q.Signers[i:i+ed25519.PublicKeySize]))
	}
	return r
}

// guardianID is a guardian key's fingerprint, the same as a credential's id: the hex of the
// key tagged as the log keeps it.
func guardianID(key []byte) string {
	return hex.EncodeToString(append([]byte{p2p.KeyEd25519}, key...))
}

// unix is a time in unix seconds; nil for 0, never.
func unix(sec int64) *timestamppb.Timestamp {
	if sec == 0 {
		return nil
	}
	return stamp(time.Unix(sec, 0))
}

// RekeyCA replaces the CA by a quorum of guardians (RFC 0014, "A guardian-quorum CA
// rekey"). The log decides every rule. Opening is the one step an admin takes with the
// node's own key, before the rotation; once the guardians have signed and the new key has
// proved itself, only the new key can sign, so the proof and the delegations of the admin
// keys the rotation ended are entries it signs offline: ask for a draft, sign it with
// `ahto p2p ca rekey`, hand it back. The gateway lets only an admin call it.
func (s *Service) RekeyCA(ctx context.Context, req *identityv1.RekeyCARequest) (*identityv1.RekeyCAResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	set := 0
	for _, f := range [][]byte{req.GetNewCa(), req.GetProof(), req.GetDelegate(), req.GetSigned()} {
		if len(f) > 0 {
			set++
		}
	}
	switch {
	case set > 1:
		return nil, status.Error(codes.InvalidArgument, "set one of new_ca, proof, delegate and signed")
	case req.GetDraft() && len(req.GetProof())+len(req.GetDelegate()) == 0:
		return nil, status.Error(codes.InvalidArgument, "a draft is of a proof or a delegation")
	case req.GetDraft() || len(req.GetSigned()) > 0:
		if s.Checkpoints == nil {
			return nil, status.Error(codes.FailedPrecondition, "this node is not a member of the authority group")
		}
	}
	switch {
	case len(req.GetNewCa()) > 0:
		return s.openRekey(cur, req.GetNewCa())
	case req.GetDraft():
		return s.rekeyDraft(req)
	case len(req.GetSigned()) > 0:
		if err := s.Checkpoints.CommitSigned(req.GetSigned(), commitWait, p2p.KindRekeyProof, p2p.KindDelegate); err != nil {
			return nil, checkpointErr(err)
		}
	case len(req.GetProof())+len(req.GetDelegate()) > 0:
		return nil, status.Error(codes.InvalidArgument, "a proof or a delegation is signed offline: ask for a draft, then hand in the signed entry")
	}
	return s.rekeyStatus(), nil
}

// openRekey writes the minimum reader entry the rekey kinds need, when the log lacks it,
// and then the entry that opens the rekey request for the tagged key newCA.
func (s *Service) openRekey(cur *session, newCA []byte) (*identityv1.RekeyCAResponse, error) {
	if len(newCA) == 0 || newCA[0] != p2p.KeyEd25519 {
		return nil, status.Error(codes.InvalidArgument, "the new CA is a tagged Ed25519 key")
	}
	if s.log.Snapshot().Rotation().MinReader < p2p.RekeyReader {
		if _, err := s.write(p2p.Draft{Kind: p2p.KindMinReader, Arg: p2p.RekeyReader}, cur.cred, "needed by the CA rekey"); err != nil {
			return nil, err
		}
	}
	if _, err := s.write(p2p.Draft{Kind: p2p.KindRekey, Expires: uint64(s.now().Add(p2p.MaxQuorumAge).Unix()), F: [][]byte{newCA}}, cur.cred, ""); err != nil { //nolint:gosec // a future time
		return nil, err
	}
	return s.rekeyStatus(), nil
}

// rekeyDraft answers the unsigned entry for the new CA to sign: its proof of the open
// request, or the delegation of an admin key.
func (s *Service) rekeyDraft(req *identityv1.RekeyCARequest) (*identityv1.RekeyCAResponse, error) {
	snap := s.log.Snapshot()
	var signer []byte
	var d p2p.Draft
	if len(req.GetProof()) > 0 {
		rk, ok := snap.Rekey(s.now().Unix())
		if !ok {
			return nil, status.Error(codes.FailedPrecondition, "no rekey is open")
		}
		signer, d = rk.Keys, p2p.Draft{Kind: p2p.KindRekeyProof, F: [][]byte{rk.ID[:], req.GetProof()}}
	} else {
		if len(req.GetDelegate()) == 0 || req.GetDelegate()[0] != p2p.KeyEd25519 {
			return nil, status.Error(codes.InvalidArgument, "an admin key is a tagged Ed25519 key")
		}
		signer, d = snap.Rotation().CA, p2p.Draft{Kind: p2p.KindDelegate, F: [][]byte{req.GetDelegate()}}
	}
	raw, err := s.log.Unsigned(signer, d)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	resp := s.rekeyStatus()
	resp.Draft = raw
	return resp, nil
}

// rekeyStatus is the open rekey request and the rotation in force.
func (s *Service) rekeyStatus() *identityv1.RekeyCAResponse {
	snap := s.log.Snapshot()
	rot := snap.Rotation()
	resp := &identityv1.RekeyCAResponse{Entries: s.log.Len(), Ca: rot.CA, MinReader: rot.MinReader, RekeyAt: rot.At, FormerAdmins: rot.Fenced}
	if q, ok := snap.Rekey(s.now().Unix()); ok {
		_, k := snap.Guardians()
		resp.Request = s.request(q, k)
	}
	return resp
}

// Package identity serves ahto.identity.v1: device-key sign-in, sessions and the authority
// status, over the membership log (RFC 0014).
package identity

import (
	"bytes"
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/p2p/authority"
	"github.com/inorbithr/ahto/src/protocol"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	// SignContext opens the text a device key signs to sign in.
	SignContext = "ahto/signin/v2\n"
	// nonceLife is how long a sign-in challenge holds.
	nonceLife = 5 * time.Minute
	// nonceLen is a challenge: 8 random bytes, the expiry, 16 bytes of HMAC.
	nonceLen = 32
	// codeLife is how long the one-time code of `ahto ui` holds.
	codeLife = 5 * time.Minute
	// liveCodes is how many one-time codes hold at once, so commands run side by side on
	// the node (ca init --wait in one terminal, guardian sign in another) each sign in.
	liveCodes = 4
	// enterprise is the session profile of 24 h sessions that ask for a reauth after an
	// hour idle; the log refuses any name but it and personal.
	enterprise = p2p.ProfileEnterprise
)

// Lease is what identity reads of the authority lease.
type Lease interface {
	Serving() bool
	// Voter reports whether this node is in the authority's voter set; only voters hold a lease.
	Voter() bool
	Status() authority.Status
}

// Service is ahto.identity.v1 on one node. Without a log it is off: every sign-in is
// refused and the gateway keeps its loopback-only rule.
type Service struct {
	identityv1.UnimplementedIdentityServiceServer

	// Public lets callers without a session read the public surface; never identity.
	Public bool
	// Builtin names the functions a call of changes nothing (protocol.ChangesNothing), so a
	// visitor or a member may call them; nil makes every function Call a write.
	Builtin func(name string) bool
	// Owner is the node's own key, tagged as the log keeps it: the one key that may mint
	// the one-time code of `ahto ui`, and the one credential Revoke refuses to end
	// (ReasonOwnNodeKey). Nil only where there is no such key.
	Owner []byte
	// Remote is allow_remote: a gateway open to remote callers mints no one-time code.
	Remote bool
	// Writer commits the entries invites write, signed with Key, the node's admin key: the
	// authority group of a node that founded the network. Nil, invites are refused.
	Writer Writer
	Key    crypto.Signer
	// Checkpoints and CA let CheckpointLog append a CA-signed checkpoint: the group, and the
	// network's CA key, held only by a node run as the CA holder (authority.checkpoint_every).
	// Nil, CheckpointLog is refused.
	Checkpoints Checkpointer
	CA          crypto.Signer
	// Self is this node's peer id, the audience of its challenges: a device key signs it,
	// so a signature made for one node never signs in at another (RFC 0030).
	Self string
	// Resolve names the repository a request's repo field will reach, by its id and its
	// identity key, the way the source service resolves it (source.Server.ResolveRepo).
	// Authorize matches a scoped role's glob on the key and then sets the field to the id. Nil, or a repo it cannot resolve to exactly one
	// repository, leaves every scoped role out: it fails closed.
	Resolve func(repo string) (id, key string, ok bool)
	// Shares and Network are what this node shares with the network this log serves: a
	// member's read of a repository needs Shares.Allows(Network, repo, AccessRead) (RFC 0034).
	// A nil Shares shares nothing, so a remote member reads no repository.
	Shares  *p2p.Shares
	Network string
	// AnyRepoKey says whether some repository of the lake, removed ones included, has an identity
	// key that match accepts (source.Server.AnyRepoKey). With a never_share list it lets a free SQL
	// query through while the lake holds nothing barred. A name limits it to the repositories that
	// carry it, those a gc took out of the lake included, so a name that is not one live
	// repository's is judged by all of them; empty means every repository whose rows are still in
	// the lake. Nil: assume it does (closed).
	AnyRepoKey func(name string, match func(key string) bool) bool
	// LocalAgents is this node's own list of agent credentials, kept beside the node's files
	// and never in the membership log, which every node of the network replays. A credential on
	// it reads as a caller on this machine does (Authorize), on this node only. Nil: none.
	LocalAgents *LocalAgents
	// TaskRepo is the repository id of a task, "" for none, false when there is no such task
	// (task.Server.RepositoryOf). A scoped tasks.write grant holds for the tasks of the
	// repositories its glob matches; without it no scoped task grant holds (closed).
	TaskRepo func(taskID string) (repo string, ok bool)
	// TaskRepos and ArtifactRepos are every repository a task or an artifact is about, by id or
	// identity key, removed ones included (task.Server.RepositoriesOf). The never_share list is
	// judged by all of them (RFC 0062), and an error counts as barred. Without TaskRepos it asks
	// TaskRepo.
	TaskRepos, ArtifactRepos func(id string) ([]string, error)
	// BlobBarred says whether a stored blob, by its sha256, is kept from a caller for a barred
	// project's sake; private is whether the caller sees private artifacts (task.Server.BlobBarred).
	BlobBarred func(sha string, private bool, barred func(repo string) bool) bool
	// Origins are the web origins passkeys are used from besides loopback ones
	// (protocol.origins); a loopback gateway refuses every other origin itself.
	Origins []string
	// TesterLimits is protocol.limits.tester, which an invite page shows a tester: what a
	// read-only person may do a second. The zero value shows none.
	TesterLimits protocol.Tester
	// SignIn is the provider sign-in (Google, GitHub; atlas/rfc/0059): the client secrets, the
	// seed the sealed store derives from and this gateway's port. Nil leaves it off.
	SignIn *SignInConfig

	// Kick ends, now, the open streams of a person that the recheck no longer lets through, and
	// says how many it ended (protocol.Gateway.Kick). The runs a caller dispatched are streams
	// too, so the same call cuts them. Nil: none.
	Kick func(person string) int
	// CutDevices closes the device connections the log no longer allows, at once, and says how
	// many it closed (the node's own enforce). Nil: none.
	CutDevices func() int
	// SendAck tells the authority that this node applied a removal and cut (p2p.Node.SendRemovalAck
	// to the leader). It must not block. Nil on a node that keeps its receipt alone.
	SendAck func(p2p.RemovalAck)
	// Peers are the peers connected now and the ones the log names that are not, by peer id, for
	// the receipt of a removal this node wrote. Nil: this node alone.
	Peers func() (connected, offline []string)

	log      *p2p.LogV2
	lease    Lease
	root     *os.Root
	secret   [32]byte // the challenge key, new each boot, so a restart voids every challenge
	sessions *store
	invites  *inviteMetas                     // what this node keeps about each invite beside the log
	invLimit *protocol.Limiter                // invite tries per client address on a node that is not public
	clock    atomic.Pointer[func() time.Time] // the time source; tests swap it while the service runs
	audit    netIndex                         // the log as audit rows, read as it grows

	mu      sync.Mutex
	used    map[[nonceLen]byte]int64 // challenges that signed someone in, by expiry
	counts  *counters                // passkey signature counters, on this node
	journal *journal                 // this node's audit events
	mirror  *mirror                  // the audit copy for a SIEM and the retention; nil until Keep
	codes   [liveCodes]liveCode      // the live one-time codes, in memory only

	// codePause is a test hook: redeemCode calls it for a right code once after the compare (false) and
	// once after the admission is recorded (true), so a test holds it there while other tries run. Nil in production.
	codePause func(admitted bool)

	sso signIns // the provider sign-ins that are open, in memory only

	rcpt     receipts       // the removals this node saw, for GetRemoval and WatchRemoval
	waitCap  time.Duration  // 0 is removalCap; a test shortens it
	writing  atomic.Int32   // removals this node is writing and has not yet claimed the receipt of
	wake     chan struct{}  // OnChange has a new snapshot to cut for
	quit     chan struct{}  // closed to stop the cutting goroutine
	seen     uint64         // entries the cutting goroutine has read
	unhook   func()         // takes its hook off the log
	cuts     sync.WaitGroup // the cutting goroutine
	stopOnce sync.Once
}

// liveCode is a one-time code and its expiry; an empty code is a free slot.
type liveCode struct {
	code string
	exp  int64
}

// New is the identity service keeping its files in dir. A nil log is off and touches no
// disk.
// now is the service's time: the wall clock unless a test set another with setNow.
func (s *Service) now() time.Time {
	if f := s.clock.Load(); f != nil {
		return (*f)()
	}
	return time.Now()
}

// setNow makes f the service's time source, safe while the service's own goroutines run.
func (s *Service) setNow(f func() time.Time) { s.clock.Store(&f) }

func New(dir string, log *p2p.LogV2, lease Lease) (*Service, error) {
	s := &Service{log: log, lease: lease, used: map[[nonceLen]byte]int64{}}
	s.sso.limit = protocol.NewLimiter(signInRate)
	s.invLimit = protocol.NewLimiter(inviteRate)
	_, _ = rand.Read(s.secret[:])
	if log == nil {
		return s, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	idle, life := s.limits()
	if s.sessions, err = openStore(root, s.now(), idle, life); err != nil {
		_ = root.Close()
		return nil, err
	}
	if s.invites, err = openInviteMetas(root); err != nil {
		_ = root.Close()
		return nil, err
	}
	if s.counts, err = openCounters(root); err != nil {
		_ = root.Close()
		return nil, err
	}
	if s.journal, err = openJournal(root); err != nil {
		_ = errors.Join(s.counts.close(), root.Close())
		return nil, err
	}
	s.root = root
	s.pruneInvites()
	s.startCuts()
	return s, nil
}

// Close stops the audit copy after a last pass, then lets go of the identity folder.
func (s *Service) Close() error {
	if s.root == nil {
		return nil
	}
	s.stopCuts()
	err := s.mirror.close(s)
	s.mirror = nil
	return errors.Join(err, s.journal.close(s.now()), s.counts.close(), s.root.Close())
}

// on reports whether identity runs here.
func (s *Service) on() bool { return s.log != nil }

// limits are the network's session profile's: the idle limit, the log's where it sets one,
// and the life from sign-in, 0 for none. Personal is 30 days idle and no life; enterprise
// is an hour idle and a day.
func (s *Service) limits() (idle, life time.Duration) {
	snap := s.log.Snapshot()
	p := snap.Profile()
	idle = personalIdle
	if p == enterprise {
		idle, life = enterpriseIdle, enterpriseLife
	}
	if v, ok := snap.Idle(p); ok && v > 0 {
		idle = time.Duration(v) * time.Second
	}
	return idle, life
}

// Fingerprint is the network's: the hash of its genesis entry, in hex, as its sign-in
// challenges name it.
func (s *Service) Fingerprint() (string, error) {
	fp := s.log.Fingerprint()
	if fp == "" {
		return "", ErrNoGenesis
	}
	return fp, nil
}

// NotReady says why owner sign-in cannot work yet, "" when it can: with identity on, a log
// with no genesis entry has no fingerprint for a challenge to name (ErrNoGenesis). /readyz
// reports it, so a client that waits for readiness finds sign-in working. Identity off is ready.
func (s *Service) NotReady() string {
	if !s.on() || s.log.Fingerprint() != "" {
		return ""
	}
	return "the authority has no genesis yet"
}

// SignKeyChallenge is the key proof of a sign-in challenge: k signs
// SHA-256(SignText(fingerprint, nonce, origin, audience)) through p2p.SignDomain, and the
// credential id is k's log key in hex. `ahto ui` proves the node key this way for a
// one-time code, and a gateway for a session at a peer (RFC 0030).
func SignKeyChallenge(k crypto.Signer, fingerprint string, nonce []byte, origin, audience string) (*identityv1.KeySignature, error) {
	key, err := p2p.KeyV2(k)
	if err != nil {
		return nil, err
	}
	sig, err := p2p.SignDomain(k, SignContext, signBody(fingerprint, nonce, origin, audience))
	if err != nil {
		return nil, err
	}
	return &identityv1.KeySignature{CredentialId: hex.EncodeToString(key), Signature: sig}, nil
}

// SignText is what a device key signs to sign in, through SHA-256: ed25519 signs the
// digest itself, a P-256 key (WebCrypto ECDSA with SHA-256) signs the text. The audience
// is the peer id of the node that made the challenge, so a node that relays another's
// challenge gets a signature that the other refuses.
func SignText(fingerprint string, nonce []byte, origin, audience string) []byte {
	return append([]byte(SignContext), signBody(fingerprint, nonce, origin, audience)...)
}

// signBody is SignText after SignContext, the part p2p.SignDomain puts behind the domain.
func signBody(fingerprint string, nonce []byte, origin, audience string) []byte {
	return []byte(fingerprint + "\n" + hex.EncodeToString(nonce) + "\n" + origin + "\n" + audience)
}

// challenge is the nonce for rnd and exp: it names the network and the origin without any
// state, so a node checks one it made by making it again.
func (s *Service) challenge(fp, origin string, rnd []byte, exp int64) [nonceLen]byte {
	var n [nonceLen]byte
	copy(n[:8], rnd)
	binary.BigEndian.PutUint64(n[8:16], uint64(exp))
	m := hmac.New(sha256.New, s.secret[:])
	m.Write([]byte(fp))
	m.Write(binary.BigEndian.AppendUint64(nil, uint64(len(origin))))
	m.Write([]byte(origin))
	m.Write(n[:16])
	copy(n[16:], m.Sum(nil))
	return n
}

// current is the caller's session, nil for none, and whether it is stale (needs a reauth).
func (s *Service) current(ctx context.Context) (*session, bool) {
	id, ok := parseID(protocol.FromGateway(ctx, protocol.MDSession))
	if !ok {
		return nil, false
	}
	idle, life := s.limits()
	return s.session(id, idle, life)
}

// session is the live session id names, or nil. A session opened at or before the time the
// log replaced its CA is void: the rekey is the answer to a leaked key, and a session may
// have been opened with one. It is ended, so it cannot come back.
func (s *Service) session(id [32]byte, idle, life time.Duration) (*session, bool) {
	cur, stale := s.sessions.get(id, s.now(), idle, life)
	if rt := int64(s.log.Snapshot().Rotation().Time); cur != nil && rt != 0 && cur.created <= rt {
		_, _ = s.sessions.end(cur.id, endRekey)
		return nil, false
	}
	return cur, stale
}

// parseID is a session id from its hex.
func parseID(h string) (id [32]byte, ok bool) {
	if len(h) != 2*len(id) {
		return id, false
	}
	_, err := hex.Decode(id[:], []byte(h))
	return id, err == nil
}

// throttled is the refusal of a sign-in step on a public node once its bucket is empty: the start
// and finish of a sign-in and an invite's redemption are what a guesser or a crowd of strangers
// presses on. Another node (loopback, a team) is not held to it. The bucket and its rate are
// signInRate's, the one the provider sign-in uses (RFC 0032), kept per client address so a stranger cannot drain it for the owner.
func (s *Service) throttled(ctx context.Context, step string, now time.Time) error {
	if !s.Public {
		return nil
	}
	if wait := s.sso.limit.Take(step+"|"+protocol.FromGateway(ctx, protocol.MDAddr), now); wait > 0 {
		return status.Errorf(codes.ResourceExhausted, "too many %s; try again in %d seconds", step, int(wait.Seconds())+1)
	}
	return nil
}

// CreateSignInChallenge is a nonce for the caller's origin, good for five minutes.
func (s *Service) CreateSignInChallenge(ctx context.Context, _ *identityv1.CreateSignInChallengeRequest) (*identityv1.CreateSignInChallengeResponse, error) {
	if !s.on() {
		return nil, errOff
	}
	if err := s.throttled(ctx, "sign-in starts", s.now()); err != nil {
		return nil, err
	}
	fp, err := s.Fingerprint()
	if err != nil {
		return nil, err
	}
	var rnd [8]byte
	_, _ = rand.Read(rnd[:])
	exp := s.now().Add(nonceLife).Unix()
	origin := protocol.FromGateway(ctx, protocol.MDOrigin)
	n := s.challenge(fp, origin, rnd[:], exp)
	_, rp, _ := s.relyingParty(ctx) // empty where passkeys are not used from this origin
	pol, _ := s.log.Snapshot().PasskeyPolicy()
	return &identityv1.CreateSignInChallengeResponse{
		Nonce: n[:], ExpiresAt: timestamppb.New(time.Unix(exp, 0)), NetworkFingerprint: fp, RpId: rp,
		AttestationRequired: len(pol.Roots) > 0, Audience: s.Self,
	}, nil
}

// ErrNoGenesis is the answer of a member whose network has no genesis entry: identity is on,
// but the founding log is missing (never made, or its authority folder was deleted). It is
// NOT_FOUND, not FAILED_PRECONDITION, so a caller never reads it as identity off.
var ErrNoGenesis = status.Error(codes.NotFound, "the network has no genesis yet: run `ahto p2p ca init` on the node that founds it, or restore its <network>.authority/genesis")

var errOff = protocol.ReasonStatus(codes.FailedPrecondition, protocol.ReasonIdentityOff, "identity is off on this node", nil)

// The ErrorInfo reasons of a refused sign-in (RFC 0047, 2026-12-12), read from details[0].reason
// and never from the message. Each names a fault of the caller's own request, so it tells an
// attacker nothing about the network. An unknown or revoked credential and a wrong signature
// share ReasonCredentialOrSignature on purpose: two reasons would let a caller probe which
// keys are enrolled.
const (
	// ReasonBadCredentialID: the credential id is not hex.
	ReasonBadCredentialID = "bad_credential_id" //nolint:gosec // a reason code, not a credential
	// ReasonBadNonce: the nonce is not the length of a challenge.
	ReasonBadNonce = "bad_nonce"
	// ReasonChallengeMismatch: the challenge was not made for this network and origin.
	ReasonChallengeMismatch = "challenge_mismatch"
	// ReasonChallengeExpired: the challenge is older than its life.
	ReasonChallengeExpired = "challenge_expired"
	// ReasonChallengeUsed: the challenge signed a sign-in or a code already.
	ReasonChallengeUsed = "challenge_used"
	// ReasonBadSignatureEncoding: the signature has the length of no key type this node accepts
	// (a device key's is raw r||s, 64 bytes; a DER one is longer). It is judged before any
	// credential lookup, so it does not depend on whether the key is enrolled.
	ReasonBadSignatureEncoding = "bad_signature_encoding"
	// ReasonCredentialOrSignature: the credential is not live here or its signature does not
	// sign this challenge (text layout, audience, origin and hash included).
	ReasonCredentialOrSignature = "credential_or_signature" //nolint:gosec // a reason code, not a credential
	// ReasonOwnNodeKey: Revoke named the credential that is the serving gateway's own node
	// key. It is refused, FAILED_PRECONDITION, because every `ahto` command signs in with it
	// unless identity.owner_key_file names another bound key, and a revoked key can never be
	// bound again.
	ReasonOwnNodeKey = "own_node_key"
)

// VerifySignIn signs a person in with a device key's signature or a passkey's assertion
// over a challenge. With a session present it is a reauth that keeps the session: by that
// session's own person, and for a stale one by the session's own credential, which never
// moves the session's absolute end.
func (s *Service) VerifySignIn(ctx context.Context, req *identityv1.VerifySignInRequest) (resp *identityv1.VerifySignInResponse, err error) {
	if !s.on() {
		return nil, errOff
	}
	now := s.now()
	if err := s.throttled(ctx, "sign-in attempts", now); err != nil {
		return nil, err
	}
	action := "session.sign_in"
	var g p2p.Grant
	var key []byte
	defer func() { s.noteSignIn(action, req, g.Person, key, resp, err) }()
	switch p := req.GetProof().(type) {
	case *identityv1.VerifySignInRequest_Key:
		g, key, err = s.verify(ctx, req.GetNonce(), p.Key, now)
	case *identityv1.VerifySignInRequest_Passkey:
		g, key, err = s.assert(ctx, req.GetNonce(), p.Passkey, now)
	case *identityv1.VerifySignInRequest_OneTimeCode:
		return s.redeem(ctx, p.OneTimeCode)
	default:
		return nil, status.Error(codes.InvalidArgument, "a sign-in needs a proof")
	}
	if err != nil {
		return nil, err
	}
	cur, stale := s.current(ctx)
	switch {
	case cur != nil && cur.person != g.Person:
		return nil, status.Error(codes.PermissionDenied, "this session belongs to another person; sign out first")
	case stale && !bytes.Equal(key, cur.cred):
		return nil, status.Error(codes.PermissionDenied, "an idle session is kept only by the credential that signed it in")
	}
	if err := s.spend(req.GetNonce(), now); err != nil {
		return nil, err
	}
	var opened *identityv1.Session
	if cur == nil {
		if opened, err = s.open(ctx, g.Person, key, now); err != nil {
			return nil, err
		}
	} else {
		action = "session.reauth"
		s.sessions.touch(cur, now, 0)
		cur.proved.Store(now.Unix())
		opened = s.sessionPB(cur, true)
	}
	return &identityv1.VerifySignInResponse{Session: opened, Person: s.personPB(g.Person)}, nil
}

// verify checks a device key's signature over a challenge of this node for the caller's
// origin, naming this node as its audience: the grant and key it signs in, or why not. It spends nothing.
func (s *Service) verify(ctx context.Context, nonce []byte, proof *identityv1.KeySignature, now time.Time) (p2p.Grant, []byte, error) {
	fp, err := s.challenged(ctx, nonce, now)
	if err != nil {
		return p2p.Grant{}, nil, err
	}
	origin := protocol.FromGateway(ctx, protocol.MDOrigin)
	key, err := hex.DecodeString(proof.GetCredentialId())
	if err != nil {
		return p2p.Grant{}, nil, protocol.ReasonStatus(codes.InvalidArgument, ReasonBadCredentialID, "the credential id is not hex", nil)
	}
	if !p2p.KnownSigLen(len(proof.GetSignature())) {
		return p2p.Grant{}, nil, protocol.ReasonStatus(codes.Unauthenticated, ReasonBadSignatureEncoding, "the signature is not in a form this node accepts", nil)
	}
	g, ok := s.log.Snapshot().Credential(key)
	vk := key
	if !ok { // verify against a dummy key so an unknown credential costs one verify too
		vk = dummyKey(firstByte(key), len(proof.GetSignature()))
	}
	if !verifyDomain(vk, SignContext, signBody(fp, nonce, origin, s.Self), proof.GetSignature()) || !ok {
		return p2p.Grant{}, nil, protocol.ReasonStatus(codes.Unauthenticated, ReasonCredentialOrSignature, "the signature does not sign this challenge with a live credential", nil)
	}
	return g, key, nil
}

func firstByte(b []byte) byte {
	if len(b) == 0 {
		return 0
	}
	return b[0]
}

// challenged checks that nonce is a live challenge of this node for the caller's origin and
// answers the network fingerprint it names. It spends nothing.
func (s *Service) challenged(ctx context.Context, nonce []byte, now time.Time) (string, error) {
	fp, err := s.Fingerprint()
	if err != nil {
		return "", err
	}
	if len(nonce) != nonceLen {
		return "", protocol.ReasonStatus(codes.InvalidArgument, ReasonBadNonce, "the nonce is not a challenge", nil)
	}
	exp := int64(binary.BigEndian.Uint64(nonce[8:16]))
	want := s.challenge(fp, protocol.FromGateway(ctx, protocol.MDOrigin), nonce[:8], exp)
	if !hmac.Equal(want[16:], nonce[16:]) {
		return "", protocol.ReasonStatus(codes.Unauthenticated, ReasonChallengeMismatch, "the challenge is not for this network and origin", nil)
	}
	if now.Unix() >= exp {
		return "", protocol.ReasonStatus(codes.Unauthenticated, ReasonChallengeExpired, "the challenge has expired", nil)
	}
	return fp, nil
}

// CreateOneTimeCode is the code `ahto ui` prints, for the node's own key only. The
// gateway lets only loopback callers reach it (Authorize).
func (s *Service) CreateOneTimeCode(ctx context.Context, req *identityv1.CreateOneTimeCodeRequest) (*identityv1.CreateOneTimeCodeResponse, error) {
	if !s.on() {
		return nil, errOff
	}
	if s.Owner == nil || s.Remote {
		return nil, errNoCode
	}
	now := s.now()
	_, key, err := s.verify(ctx, req.GetNonce(), req.GetKey(), now)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(key, s.Owner) {
		return nil, status.Error(codes.PermissionDenied, "only the node's own key mints a one-time code")
	}
	if err := s.spend(req.GetNonce(), now); err != nil {
		return nil, err
	}
	var rnd [5]byte
	_, _ = rand.Read(rnd[:])
	code, exp := base32.StdEncoding.EncodeToString(rnd[:]), now.Add(codeLife)
	s.mu.Lock()
	copy(s.codes[1:], s.codes[:]) // newest first; the oldest drops off the end
	s.codes[0] = liveCode{code, exp.Unix()}
	s.mu.Unlock()
	return &identityv1.CreateOneTimeCodeResponse{Code: code, ExpiresAt: timestamppb.New(exp)}, nil
}

var errNoCode = status.Error(codes.FailedPrecondition, "one-time codes are off: the gateway allows remote callers")

// redeem signs the caller in as the node owner with a live one-time code. A right code is
// spent; a wrong one spends them all, so none is ever guessed twice.
func (s *Service) redeem(ctx context.Context, code string) (*identityv1.VerifySignInResponse, error) {
	if s.Owner == nil || s.Remote {
		return nil, errNoCode
	}
	if cur, _ := s.current(ctx); cur != nil {
		return nil, status.Error(codes.PermissionDenied, "a one-time code does not reauthenticate a session")
	}
	now := s.now()
	ok := false
	s.mu.Lock()
	for i := range s.codes {
		c := &s.codes[i]
		if c.code != "" && now.Unix() < c.exp && subtle.ConstantTimeCompare([]byte(code), []byte(c.code)) == 1 {
			ok, *c = true, liveCode{}
		}
	}
	if !ok {
		s.codes = [liveCodes]liveCode{}
	}
	s.mu.Unlock()
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "the one-time code is not valid")
	}
	g, ok := s.log.Snapshot().Credential(s.Owner)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "the node's key is not a live credential")
	}
	opened, err := s.open(ctx, g.Person, s.Owner, now)
	if err != nil {
		return nil, err
	}
	return &identityv1.VerifySignInResponse{Session: opened, Person: s.personPB(g.Person)}, nil
}

// spend records a verified challenge until it expires, so it serves once: one sign-in or
// one code.
func (s *Service) spend(nonce []byte, now time.Time) error {
	n := [nonceLen]byte(nonce)
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, e := range s.used {
		if e <= now.Unix() {
			delete(s.used, k)
		}
	}
	if _, seen := s.used[n]; seen {
		return protocol.ReasonStatus(codes.Unauthenticated, ReasonChallengeUsed, "the challenge was used already", nil)
	}
	s.used[n] = int64(binary.BigEndian.Uint64(nonce[8:16]))
	return nil
}

// open starts a session and sends its secret to the gateway, which alone hands it on. The answer
// is the session as the API shows it to the caller that opened it: a web page's holds the second
// part of the secret (page_secret), which goes nowhere else.
func (s *Service) open(ctx context.Context, person string, cred []byte, now time.Time) (*identityv1.Session, error) {
	var b [64]byte
	_, _ = rand.Read(b[:])
	secret, second := b[:32], ""
	n := &session{person: person, cred: cred, client: protocol.FromGateway(ctx, protocol.MDClient), created: now.Unix(), parts: 1}
	if protocol.FromGateway(ctx, protocol.MDPage) != "" {
		n.id, n.parts, second = sha256.Sum256(b[:]), 2, hex.EncodeToString(b[32:])
	} else {
		n.id = sha256.Sum256(secret)
	}
	n.used.Store(now.Unix())
	n.proved.Store(now.Unix())
	if err := s.sessions.add(n); err != nil {
		return nil, status.Error(codes.Internal, "the session was not stored")
	}
	if err := grpc.SetHeader(ctx, metadata.Pairs(protocol.MDSetSession, hex.EncodeToString(secret))); err != nil {
		_, _ = s.sessions.end(n.id, endUndelivered)
		return nil, status.Error(codes.Internal, "the session could not be sent")
	}
	pb := s.sessionPB(n, true)
	if second != "" {
		pb.PageSecret = &second
	}
	return pb, nil
}

// sessionPB is a session as the API shows it, under the network's profile: the personal
// one has no absolute end.
func (s *Service) sessionPB(n *session, current bool) *identityv1.Session {
	idle, life := s.limits()
	used, created := time.Unix(n.used.Load(), 0), time.Unix(n.created, 0)
	pb := &identityv1.Session{
		Id: hex.EncodeToString(n.id[:]), PersonId: n.person, CredentialId: hex.EncodeToString(n.cred),
		CreatedAt: timestamppb.New(created), LastUsedAt: timestamppb.New(used),
		IdleExpiresAt: timestamppb.New(used.Add(idle)), Current: current, Client: n.client,
	}
	if life > 0 {
		pb.ExpiresAt, pb.NeedsReauth = timestamppb.New(created.Add(life)), idleAt(n, s.now(), idle)
	}
	return pb
}

// GetAuthorityStatus is the authority as this node sees it.
func (s *Service) GetAuthorityStatus(context.Context, *identityv1.GetAuthorityStatusRequest) (*identityv1.GetAuthorityStatusResponse, error) {
	return s.AuthorityStatus(), nil
}

// AuthorityStatus is what GetAuthorityStatus and the base service's WatchStatus answer,
// from the lease: OFF without a v2 log, RECONNECTING without a lease, NOT_VOTER when this
// node is outside authority.voters (it never holds a lease, so it is not reconnecting). Times are cut to
// the second, so two statuses compare equal until something a reader sees changes.
func (s *Service) AuthorityStatus() *identityv1.GetAuthorityStatusResponse {
	switch {
	case !s.on():
		return &identityv1.GetAuthorityStatusResponse{LeaseState: identityv1.GetAuthorityStatusResponse_LEASE_STATE_OFF}
	case s.lease == nil:
		return &identityv1.GetAuthorityStatusResponse{LeaseState: identityv1.GetAuthorityStatusResponse_LEASE_STATE_RECONNECTING}
	}
	if !s.lease.Voter() {
		return &identityv1.GetAuthorityStatusResponse{LeaseState: identityv1.GetAuthorityStatusResponse_LEASE_STATE_NOT_VOTER}
	}
	st := s.lease.Status()
	outage := identityv1.OutagePolicy_OUTAGE_POLICY_FAIL_CLOSED
	if st.Outage > 0 {
		outage = identityv1.OutagePolicy_OUTAGE_POLICY_SERVE_LAST_VERIFIED
	}
	return &identityv1.GetAuthorityStatusResponse{
		LeaseState:             identityv1.GetAuthorityStatusResponse_LeaseState(st.State), // the same order
		LeaseExpiresAt:         stamp(st.LeaseEnd),
		LastVerifiedAt:         stamp(st.LastVerified),
		ServeLastVerifiedUntil: stamp(st.ServeUntil),
		Epoch:                  st.Epoch,
		CertificateNotAfter:    stamp(st.NotAfter),
		CertificateSuperseded:  s.log.Snapshot().CertStale(),
		HeadSeq:                st.Seq,
		HeadHash:               st.Head[:],
		Outage:                 outage,
	}
}

// stamp is t to the second; nil for the zero time.
func stamp(t time.Time) *timestamppb.Timestamp {
	return protocol.Stamp(t.Truncate(time.Second))
}

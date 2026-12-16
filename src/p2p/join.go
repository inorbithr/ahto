package p2p

import (
	"bytes"
	"context"
	"crypto"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"golang.org/x/text/unicode/norm"

	"github.com/inorbithr/ahto/src/p2p/paircode"
)

// The join protocol (RFC 0051 section 7, "(1) Join requests" and "(3) The compare code"),
// Proto(network, "join"), served by a node that holds the CA key. One exchange of frames
// (NextFrame framing, a status byte first in every answer):
//
//	joiner -> admin  first: frame{ invite text, name, kind (1 byte), commit (32 bytes),
//	                 signing_key (0 or 65 bytes), proof (0 or 64 bytes) }, each a frame
//	admin  -> joiner 0 || Na   or   1 || reason
//	joiner -> admin  Nj (32 bytes)
//	admin  -> joiner 0         or   1 || reason
//
// Both sides then hash paircode.Transcript and show paircode.Code.

// joinDrain is how long the admin waits for the joiner to close after the last answer.
const joinDrain = 2 * time.Second

// MaxNameLen is the longest join name, in bytes.
const MaxNameLen = 64

// InviteInfo is what the join protocol needs of an invite the opener accepted.
type InviteInfo struct {
	ID, Network string
	Expires     time.Time
	// Bootstrap are the multiaddrs ending in /p2p/<id> the invite names: where its admin is.
	Bootstrap []string
}

// InviteOpener checks an invite's text: its format, the CA signature, the expiry at now and
// the fingerprint (the invite package's Open). The invite package imports this one, so the
// command line passes the function in (Ops.OpenInvite) rather than this package importing it.
type InviteOpener func(text, fingerprint string, now time.Time) (InviteInfo, error)

// joinRefusal is a refusal the admin sends back: its reason is one of the Reason constants.
type joinRefusal string

func (r joinRefusal) Error() string { return "p2p join: refused: " + string(r) }

// ValidJoinName reports whether name is shown as is: at most MaxNameLen bytes of NFC text with
// no control or format character, so no bidi override can reorder what the admin reads.
func ValidJoinName(name string) bool {
	if len(name) > MaxNameLen || !utf8.ValidString(name) || !norm.NFC.IsNormalString(name) {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return false
		}
	}
	return true
}

func writeStatus(w io.Writer, code byte, rest []byte) error {
	return writeAll(w, AppendFrame(nil, append([]byte{code}, rest...)))
}

func writeAll(w io.Writer, b []byte) error { _, err := w.Write(b); return err }

// holdsCA reports whether this node keeps the CA key file; only such a node serves join.
func holdsCA(s Settings, n Network) bool {
	if n.Admit() != AdmitMembers {
		return false
	}
	fi, err := os.Stat(s.CAKeyPath(n))
	return err == nil && fi.Mode().IsRegular()
}

// serveJoin registers the join handler: nd must hold the CA key and know an opener.
func (nd *Node) serveJoin(open InviteOpener, revoked *Revoked) {
	if !nd.admin || open == nil {
		return
	}
	nd.open, nd.revoked = open, revoked
	nd.h.SetStreamHandler(nd.pair.join, nd.handleJoin)
}

// handleJoin is the admin side of the exchange. The stream is a pairing connection's only
// join stream (the resource manager's SetProtocol refused a second); the connection closes
// when the exchange ends.
func (nd *Node) handleJoin(st network.Stream) {
	if !nd.hold() {
		_ = st.Reset()
		return
	}
	defer nd.wg.Done()
	from := st.Conn().RemotePeer()
	pc := nd.pair.lookup(from)
	if pc == nil { // not a pairing peer: a member needs no join
		_ = st.Reset()
		return
	}
	defer nd.pair.finish(pc)
	nd.pair.keep(pc, st.Conn()) // the joiner's other connection of the dial has done its part
	_ = st.SetReadDeadline(time.Now().Add(PairingFirstMessage))
	lr := io.LimitReader(st, JoinReadLimit)
	var ipb [16]byte
	err := nd.joinExchange(st, lr, from, pairSource(st.Conn(), &ipb))
	var ref joinRefusal
	if errors.As(err, &ref) {
		_ = writeStatus(st, 1, []byte(ref))
	} else if err != nil {
		_ = st.Reset()
		return
	}
	// Let the answer reach the joiner before the connection closes under it: it closes its
	// side when it has read the answer (or at the deadline).
	_ = st.CloseWrite()
	_ = st.SetReadDeadline(time.Now().Add(joinDrain))
	_, _ = io.Copy(io.Discard, io.LimitReader(st, 1))
}

// pairSource is the bucket key of a pairing connection's remote IP, written into buf, nil when
// it has none. A relayed (limited) connection has none: its remote address is the relay's, and
// the relay's IP is not the peer's, so it must not give every relayed peer one budget.
func pairSource(c network.Conn, buf *[16]byte) []byte {
	if c.Stat().Limited {
		return nil
	}
	return ipKey(c.RemoteMultiaddr(), buf)
}

// joinExchange runs the exchange after the stream is accepted; r reads at most JoinReadLimit;
// ip is the remote address's bucket key (nil when it is not IP based).
func (nd *Node) joinExchange(w network.Stream, r io.Reader, from peer.ID, ip []byte) error {
	msg, err := ReadFrame(r, JoinReadLimit)
	if err != nil {
		return err
	}
	_ = w.SetDeadline(time.Now().Add(PairingLife))
	text, rest, err := NextFrame(msg, JoinReadLimit)
	if err != nil {
		return joinRefusal(ReasonJoinFrameRefused)
	}
	name, rest, err := NextFrame(rest, MaxNameLen)
	if err != nil {
		return joinRefusal(ReasonJoinNameRefused)
	}
	kind, rest, err := NextFrame(rest, 1)
	if err == nil && len(kind) == 1 && kind[0] == joinQueryKind {
		// A status query has its own cell: a joiner that polls must not spend its announce.
		if !nd.pair.lim.statusAllowed(from, nd.pair.lim.now()) {
			return joinRefusal(ReasonJoinRateLimited)
		}
		return nd.answerJoinQuery(w, from)
	}
	// One announce per peer per 10 s. A peer that has a waiting request under this name is let
	// through again (a joiner that restarted lost its record): the new request replaces the old,
	// and the invite is compared once it is opened, below. Any other announce is refused here.
	limited := !nd.pair.lim.announceAllowed(from, nd.pair.lim.now())
	if limited && !nd.pair.waiting(from, "", string(name)) {
		return joinRefusal(ReasonJoinRateLimited)
	}
	if err != nil || len(kind) != 1 || int(kind[0]) >= len(DeviceKinds) {
		return joinRefusal(ReasonJoinFrameRefused)
	}
	commit, rest, err := NextFrame(rest, paircode.CommitLen)
	if err != nil || len(commit) != paircode.CommitLen {
		return joinRefusal(ReasonCommitMismatch)
	}
	skey, rest, err := NextFrame(rest, SigningKeyLen)
	if err != nil || !ValidSigningKeyShape(skey) {
		return joinRefusal(ReasonSigningKeyInvalid)
	}
	proof, rest, err := NextFrame(rest, SigningProofLen)
	if err != nil || len(rest) != 0 {
		return joinRefusal(ReasonSigningProofInvalid)
	}
	if !ValidJoinName(string(name)) {
		return joinRefusal(ReasonJoinNameRefused)
	}
	if !nd.pair.lim.checksOpen(ip, nd.pair.lim.now()) { // failed checks are spent: no Ed25519 verify
		return joinRefusal(ReasonJoinRateLimited)
	}
	info, err := nd.checkInvite(string(text))
	if err != nil {
		var ref joinRefusal
		if errors.As(err, &ref) {
			nd.pair.lim.checkFailed(ip, nd.pair.lim.now())
		}
		return err
	}
	if limited && !nd.pair.waiting(from, info.ID, string(name)) {
		return joinRefusal(ReasonJoinRateLimited)
	}
	// The proof is an ECDSA verify: only a holder of a valid invite reaches it.
	if err := checkSigningProof(skey, proof, nd.n.ID, []byte(from), info.ID); err != nil {
		return err
	}
	na, err := paircode.NewNonce()
	if err != nil {
		return err
	}
	if err := writeStatus(w, 0, na); err != nil {
		return err
	}
	nj, err := ReadFrame(r, paircode.NonceLen)
	if err != nil {
		return err
	}
	if paircode.CheckCommit(commit, nj) != nil {
		return joinRefusal(ReasonCommitMismatch)
	}
	tr := paircode.Transcript{
		Network: nd.n.ID, InviteID: info.ID, JoinerPeerID: []byte(from), AdminPeerID: []byte(nd.h.ID()),
		Name: string(name), DeviceKind: DeviceKinds[kind[0]], Commit: commit, Nj: nj, Na: na, SigningKey: skey,
	}
	code := paircode.Code(tr.Hash())
	// The exchange took up to PairingLife: the invite may have expired or been revoked since checkInvite.
	if !info.Expires.IsZero() && !time.Now().Before(info.Expires) {
		return joinRefusal(ReasonInviteExpired)
	}
	if err := nd.checkRevoked(info.ID); err != nil {
		return err
	}
	req := JoinRequest{Peer: from, Name: string(name), Kind: kind[0], InviteID: info.ID, Code: code, Expires: info.Expires, SigningKey: bytes.Clone(skey)}
	req.setSource(ip)
	if !nd.pair.add(req) {
		return joinRefusal(ReasonJoinRequestsFull)
	}
	return writeStatus(w, 0, nil)
}

// joinQueryKind in the kind frame makes the first message a status query, not an announce: the
// joiner asks where its request stands. The rest of the message is ignored.
const joinQueryKind = 0xff

// JoinState is where a joiner's request stands, as the joiner and the admin both name it.
type JoinState uint8

// The states of a join request. JoinNone is a node that sent none.
const (
	JoinNone JoinState = iota
	JoinPending
	JoinAdmitted
	JoinDeclined
	JoinExpired
)

// answerJoinQuery is the admin's answer to a status query: the joiner's request is listed
// (pending), its log entry is live (admitted) or revoked (declined), or it is neither (expired).
func (nd *Node) answerJoinQuery(w network.Stream, from peer.ID) error {
	st := JoinExpired
	if live, named := nd.g.policy.Load().standing(from); named {
		st = JoinDeclined
		if live {
			st = JoinAdmitted
		}
	} else if _, ok := nd.pair.pending(from.String(), ""); ok {
		st = JoinPending
	}
	return writeStatus(w, 0, []byte{byte(st)})
}

// joinRecord is what a joiner keeps of its last announce.
type joinRecord struct {
	admin     peer.AddrInfo
	code      string
	announced time.Time
	expires   time.Time // when the admin forgets the request: the invite's end or JoinRequestLife
	state     JoinState
	checked   time.Time
}

// joinStatus is a joiner's record of its request.
type joinStatus struct {
	mu  sync.Mutex
	rec *joinRecord
}

// checkInvite opens the invite against this node's CA and log and refuses an expired, revoked
// or unknown one. The error is a joinRefusal.
func (nd *Node) checkInvite(text string) (InviteInfo, error) {
	info, err := nd.open(text, nd.fingerprint(), time.Now())
	if err != nil || info.Network != nd.n.ID || !ValidInviteID(info.ID) {
		if err != nil && !info.Expires.IsZero() && !time.Now().Before(info.Expires) {
			return info, joinRefusal(ReasonInviteExpired)
		}
		return info, joinRefusal(ReasonInviteUnknown)
	}
	return info, nd.checkRevoked(info.ID)
}

// checkRevoked refuses an invite id on the revoked list; the error is a joinRefusal.
func (nd *Node) checkRevoked(id string) error {
	if nd.revoked == nil {
		return nil
	}
	gone, err := nd.revoked.Has(nd.n.ID, id, time.Now)
	if err != nil {
		return err
	}
	if gone {
		return joinRefusal(ReasonInviteRevoked)
	}
	return nil
}

// JoinResult is what a finished announce gives the joiner: the six digits to compare and the
// admin's peer id.
type JoinResult struct {
	Code  string
	Admin peer.ID
}

// Announce is the joiner side: it opens the join stream to admin, sends the invite text, the
// name and the device kind with a commit, and the answer key (a P-256 signer, or nil) with its proof of possession, answers with its nonce and returns the compare code.
// inviteID is the id of the invite (the joiner opened it already). A refusal is an error whose text is the admin's reason. The caller has a connection to admin
// or an address to dial it by (nd.Host()).
func (nd *Node) Announce(ctx context.Context, admin peer.ID, invite, inviteID, name string, kind uint8, answerKey crypto.Signer) (JoinResult, error) {
	return nd.announce(ctx, admin, invite, inviteID, name, kind, answerKey, time.Time{})
}

// openJoin opens the join stream to admin. A dial can end with two connections (QUIC and TCP);
// the admin holds both under one slot until the join opens on one. An admin from before that
// refused the second and could keep the one this side dropped: the host then answers
// "connection failed" with none left, and the dial is made once more after pairing.redial, when
// that admin gives the dead slot to a newcomer. A stream that fails with a connection up is final.
func (nd *Node) openJoin(ctx context.Context, admin peer.ID) (network.Stream, error) {
	st, err := nd.h.NewStream(ctx, admin, nd.pair.join)
	if err == nil || nd.pair.redial <= 0 || len(nd.h.Network().ConnsToPeer(admin)) > 0 {
		return st, err
	}
	select {
	case <-ctx.Done():
		return nil, err
	case <-time.After(nd.pair.redial):
	}
	return nd.h.NewStream(ctx, admin, nd.pair.join)
}

// announce is Announce for a caller that knows when the invite ends (zero: it does not), so
// JoinStatus stops asking then.
func (nd *Node) announce(ctx context.Context, admin peer.ID, invite, inviteID, name string, kind uint8, answerKey crypto.Signer, inviteEnd time.Time) (JoinResult, error) {
	if !ValidJoinName(name) || int(kind) >= len(DeviceKinds) {
		return JoinResult{}, errors.New("p2p join: the name or device kind is not valid")
	}
	nj, err := paircode.NewNonce()
	if err != nil {
		return JoinResult{}, err
	}
	commit, err := paircode.Commit(nj)
	if err != nil {
		return JoinResult{}, err
	}
	var skey, proof []byte
	if answerKey != nil {
		if skey, proof, err = signingProof(answerKey, nd.n.ID, []byte(nd.h.ID()), inviteID); err != nil {
			return JoinResult{}, err
		}
	}
	st, err := nd.openJoin(ctx, admin)
	if err != nil {
		return JoinResult{}, err
	}
	defer func() { _ = st.Close() }()
	_ = st.SetDeadline(time.Now().Add(PairingLife))
	first := AppendFrame(nil, []byte(invite))
	first = AppendFrame(first, []byte(name))
	first = AppendFrame(first, []byte{kind})
	first = AppendFrame(first, commit[:])
	first = AppendFrame(first, skey)
	first = AppendFrame(first, proof)
	if err := writeAll(st, AppendFrame(nil, first)); err != nil {
		return JoinResult{}, err
	}
	na, err := readAnswer(st, paircode.NonceLen)
	if err != nil {
		return JoinResult{}, err
	}
	if err := writeAll(st, AppendFrame(nil, nj)); err != nil {
		return JoinResult{}, err
	}
	if _, err := readAnswer(st, 0); err != nil {
		return JoinResult{}, err
	}
	tr := paircode.Transcript{
		Network: nd.n.ID, InviteID: inviteID, JoinerPeerID: []byte(nd.h.ID()), AdminPeerID: []byte(admin),
		Name: name, DeviceKind: DeviceKinds[kind], Commit: commit[:], Nj: nj, Na: na, SigningKey: skey,
	}
	res := JoinResult{Code: paircode.Code(tr.Hash()), Admin: admin}
	nd.noteAnnounce(res, inviteEnd)
	return res, nil
}

// noteAnnounce keeps the request for JoinStatus.
func (nd *Node) noteAnnounce(res JoinResult, inviteEnd time.Time) {
	now := nd.pair.lim.now()
	exp := now.Add(JoinRequestLife)
	if !inviteEnd.IsZero() && inviteEnd.Before(exp) {
		exp = inviteEnd
	}
	nd.join.mu.Lock()
	nd.join.rec = &joinRecord{admin: nd.h.Peerstore().PeerInfo(res.Admin), code: res.Code, announced: now, expires: exp, state: JoinPending}
	nd.join.mu.Unlock()
}

// JoinStatus is where this node's last join request stands, with its compare code, admin and
// times; JoinNone when it sent none. A request that is pending asks the admin on a fresh
// pairing connection, at most once per JoinPeerInterval (the admin's own limit); between, and
// when the admin cannot be reached, the answer is the last one. This node's own log naming it
// settles it as admitted without asking.
func (nd *Node) JoinStatus(ctx context.Context) (st JoinState, code string, admin peer.ID, announced, checked time.Time) {
	nd.join.mu.Lock()
	r := nd.join.rec
	if r == nil {
		nd.join.mu.Unlock()
		return JoinNone, "", "", time.Time{}, time.Time{}
	}
	now := nd.pair.lim.now()
	var ask bool
	var to peer.AddrInfo
	if r.state == JoinPending {
		switch live, named := nd.g.policy.Load().standing(nd.h.ID()); {
		case named && live:
			r.state = JoinAdmitted
		case now.Sub(r.checked) >= JoinPeerInterval && now.Before(r.expires):
			r.checked, ask, to = now, true, r.admin // set first: a concurrent call asks nothing
		}
	}
	nd.join.mu.Unlock()
	var got JoinState
	var err error
	if ask { // the network is never reached under the lock: a poll must not hold up an announce
		got, err = nd.queryJoin(ctx, to)
	}
	nd.join.mu.Lock()
	defer nd.join.mu.Unlock()
	if ask && err == nil && nd.join.rec == r && r.state == JoinPending {
		r.state = got
	}
	r = nd.join.rec // a new announce may have replaced the record meanwhile: answer the current one
	if r.state == JoinPending && !now.Before(r.expires) {
		r.state = JoinExpired
	}
	return r.state, r.code, r.admin.ID, r.announced, r.checked
}

// queryJoin asks the admin where this node's request stands. The admin serves one join stream
// per pairing connection, so the connection the announce used is closed first (closeIdleConns).
func (nd *Node) queryJoin(ctx context.Context, admin peer.AddrInfo) (JoinState, error) {
	ctx, cancel := context.WithTimeout(ctx, PairingLife)
	defer cancel()
	nd.closeIdleConns(admin.ID)
	if err := nd.h.Connect(ctx, admin); err != nil {
		return 0, err
	}
	st, err := nd.h.NewStream(ctx, admin.ID, nd.pair.join)
	if err != nil {
		return 0, err
	}
	defer func() { _ = st.Close() }()
	_ = st.SetDeadline(time.Now().Add(PairingLife))
	first := AppendFrame(nil, nil)
	first = AppendFrame(first, nil)
	first = AppendFrame(first, []byte{joinQueryKind})
	if err := writeAll(st, AppendFrame(nil, first)); err != nil {
		return 0, err
	}
	b, err := readAnswer(st, 1)
	if err != nil {
		return 0, err
	}
	// An admitted peer is no pairing peer, so the admin never answers admitted: a wire answer
	// of it is refused, and admitted is only what this node's own log says.
	if b[0] < byte(JoinPending) || b[0] > byte(JoinExpired) || b[0] == byte(JoinAdmitted) {
		return 0, errors.New("p2p join: the status is not known")
	}
	return JoinState(b[0]), nil
}

// closeIdleConns closes the connections to id that carry no stream but a finished join stream:
// the one the announce used. A connection with any other stream stays, so the admin being a
// peer for other work (a stream it opened) is not cut; ClosePeer would drop them all.
func (nd *Node) closeIdleConns(id peer.ID) {
	for _, c := range nd.h.Network().ConnsToPeer(id) {
		idle := true
		for _, st := range c.GetStreams() {
			if st.Protocol() != nd.pair.join {
				idle = false
				break
			}
		}
		if idle {
			_ = c.Close()
		}
	}
}

// readAnswer reads one answer frame: status 0 with want bytes, or status 1 with a reason.
func readAnswer(r io.Reader, want int) ([]byte, error) {
	b, err := ReadFrame(io.LimitReader(r, JoinReadLimit), JoinReadLimit)
	if err != nil {
		return nil, fmt.Errorf("p2p join: %w", err)
	}
	if len(b) == 0 {
		return nil, errors.New("p2p join: empty answer")
	}
	if b[0] != 0 {
		return nil, joinRefusal(cleanReason(b[1:]))
	}
	if len(b)-1 != want {
		return nil, errors.New("p2p join: the answer has the wrong length")
	}
	return b[1:], nil
}

// maxReasonLen is the longest admin reason a joiner repeats in its error.
const maxReasonLen = 64

// cleanReason is an admin's refusal text made safe to show: at most maxReasonLen bytes, and
// anything but printable ASCII becomes '?', so a hostile admin cannot put control characters,
// escape sequences or a long text into the joiner's error.
func cleanReason(b []byte) []byte {
	b = bytes.Clone(b[:min(len(b), maxReasonLen)])
	for i, c := range b {
		if c < 0x20 || c > 0x7e {
			b[i] = '?'
		}
	}
	return b
}

// settleJoinRequests drops the join requests of peers the log names now (admitted or revoked).
func (nd *Node) settleJoinRequests(p *Policy) { nd.pair.settle(p.decided) }

// JoinRequests is the waiting join requests, oldest first, with the channel that closes at the
// next change and the time the next one expires (zero for none).
func (nd *Node) JoinRequests() ([]JoinRequest, <-chan struct{}, time.Time) {
	return nd.pair.list(nd.g.policy.Load().decided)
}

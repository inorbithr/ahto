package cli

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/rs/zerolog/log"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/timestamppb"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/p2p/authority"
	"github.com/inorbithr/ahto/src/settings"
)

// errOtherFirstKey: the founding of a network whose sign-in was never on names a key that the
// one who begins now did not bring (RFC 0059, "the first key turns sign-in on").
var errOtherFirstKey = errors.New("the network's founding names another key")

// foundingPerson is the id of a founding's one person, the owner.
const foundingPerson = "owner"

// signInBegan is the mark beside a founding that says how far its sign-in came. It is a file and
// not the setting, which whoever holds the write token can change.
func signInBegan(s p2p.Settings, n p2p.Network) string {
	return filepath.Join(s.AuthorityDir(n), "began")
}

// What the mark says. A founding without one is as it was before there was a mark: nothing is
// refused because of it.
const (
	beganPending  = "pending"  // a first key wrote the founding, and sign-in was never on with it
	beganStarting = "starting" // the same, and the setting is about to be saved
	beganOn       = "on"       // sign-in was on
)

// began is what the mark of network n says, "" when there is none.
func began(s p2p.Settings, n p2p.Network) (string, error) {
	b, err := os.ReadFile(signInBegan(s, n))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(string(b)), err
}

func markBegan(s p2p.Settings, n p2p.Network, what string) error {
	return settings.WriteFile(signInBegan(s, n), []byte(what+"\n"))
}

// settleFirstKeys is run when the gateway starts, before its nodes. A first key that did not get to
// its end leaves "starting", maybe with the setting saved. Sign-in was never on then, so the gateway
// does not go on with that founding: the setting is taken out, and the same key begins again, which
// brings the founding up to date. The answer is cfg as it runs.
func settleFirstKeys(ctx context.Context, cfg Settings) (Settings, error) {
	s, took := cfg.P2P, false
	for i, n := range s.Networks {
		if !s.Enabled {
			continue
		}
		mark, err := began(s, n)
		if err != nil {
			return cfg, err
		}
		if mark != beganStarting {
			continue
		}
		if n.Authority.Member {
			if !took {
				cfg.P2P.Networks, took = slices.Clone(s.Networks), true
			}
			cfg.P2P.Networks[i].Authority.Member = false
			log.Warn().Str("network", n.ID).Msg("identity: a start of sign-in did not finish, so the gateway goes on without sign-in; run `ahto identity first-key` again with the same key")
		}
		if err := takeOut(ctx, s, n); err != nil {
			log.Error().Err(err).Str("network", n.ID).Msg("identity: authority.member could not be taken out of the saved settings; the next start tries again")
		}
	}
	if !took {
		return cfg, nil
	}
	return cfg, cfg.neverNeedsSignIn() // it was read with sign-in on
}

// takeOut takes authority.member of n out of the saved settings and marks that sign-in never began.
// The mark says pending only when the setting is read as off: a gateway that starts with the
// setting on and that mark refuses the key. After an error it says starting, for the next start. A
// mark that cannot be written does not keep the setting in: without it there is no sign-in to go on with.
func takeOut(ctx context.Context, s p2p.Settings, n p2p.Network) error {
	merr := markBegan(s, n, beganStarting)
	f := &firstKeys{base: ctx}
	_, now, _, err := f.network(n.ID)
	if err == nil && now.Authority.Member {
		if err = saveAuthority(ctx, n.ID, false); err == nil {
			_, now, _, err = f.network(n.ID)
		}
	}
	if err != nil {
		return errors.Join(merr, err)
	}
	if now.Authority.Member {
		return errors.Join(merr, fmt.Errorf("authority.member of network %s is set outside the saved settings", n.ID))
	}
	return markBegan(s, n, beganPending)
}

// signInWasOn reports whether sign-in ever ran on this node with network n's founding: the mark
// says so, or, for one from before there was a mark, the authority group's files are there. Files that
// cannot be read are an error, never a no.
func signInWasOn(s p2p.Settings, n p2p.Network) (bool, error) {
	mark, err := began(s, n)
	if err != nil {
		return false, err
	}
	switch mark {
	case beganOn:
		return true, nil
	case beganPending, beganStarting:
		return false, nil
	}
	return groupRan(s, n)
}

// groupRan reports whether the group of network n's identity log has its files on this node.
func groupRan(s p2p.Settings, n p2p.Network) (bool, error) {
	_, err := os.Stat(filepath.Join(s.AuthorityDir(n), "raft"))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// foundingKeys refuses the founding f of network n when an unfinished first key wrote it and it
// names an owner's key that is not among mine: whoever begins the network later in another way
// would make that key an owner without knowing it. A first key (first) is refused by any founding
// with another key.
func foundingKeys(s p2p.Settings, n p2p.Network, f *p2p.LogV2, first bool, mine ...[]byte) error {
	b, err := began(s, n)
	if err != nil {
		return err
	}
	if !first && b != beganPending && b != beganStarting {
		return nil
	}
	var other []string
	for key := range f.Snapshot().Credentials() {
		if !slices.ContainsFunc(mine, func(k []byte) bool { return string(k) == key }) {
			other = append(other, identity.KeyFingerprint([]byte(key)))
		}
	}
	if len(other) == 0 {
		return nil
	}
	return fmt.Errorf("network %s: %w, %s, from a start of sign-in that did not finish: take authority.member out of its settings, then finish with that key or set the start aside, both with `ahto identity first-key`", n.ID, errOtherFirstKey, strings.Join(other, ", "))
}

// Reasons of a first key that is refused or does not come into force.
const (
	ReasonNoFirstKeyNetwork   = "no_first_key_network" // no network here takes invites, or several do and none was named
	ReasonSignInOn            = "sign_in_on"           // sign-in is on, so a key is added with `ahto identity add-key`
	ReasonFirstKeyNonce       = "first_key_nonce"      // the nonce is unknown, used or older than its five minutes
	ReasonFirstKeySignature   = "first_key_signature"  // a signature does not hold for this network, node, log, nonce and key
	ReasonOtherFirstKey       = "other_first_key"      // a start that did not finish left a founding of another key
	ReasonFirstKeyStartFailed = "start_failed"         // the sign-in service did not start: the gateway goes on without sign-in
	ReasonFirstKeySavedNotOn  = "saved_not_on"         // the same, and the setting could not be taken back: the next start does it
	firstKeyLife              = 5 * time.Minute
)

// firstKeyState is where a network is on the way to sign-in.
type firstKeyState struct {
	Network, Peer, Fingerprint string
	State                      string   // none, waiting (a start that did not finish left a founding) or on
	Keys                       [][]byte // the owner's keys in the founding or, when on, in the log, without the node's
	Founding                   string   // the SHA-256 of the founding file of a waiting start, what discard signs
	Nonce                      []byte   // for the text to sign; none when sign-in is on
	Expires                    time.Time
}

// firstKeys turns sign-in on with a person's first key (RFC 0059, "the first key turns sign-in
// on"). base holds the settings and the way to read them again.
type firstKeys struct {
	base context.Context
	who  *signIn
	now  func() time.Time

	mu    sync.Mutex
	state firstKeyState // what the one live nonce was given for
}

func newFirstKeys(base context.Context, who *signIn) *firstKeys {
	return &firstKeys{base: base, who: who, now: time.Now}
}

// network is the network a first key may begin: id, or the one network that takes invites on
// this node. ca is its CA key.
func (f *firstKeys) network(id string) (s p2p.Settings, n p2p.Network, ca crypto.PrivKey, err error) {
	cfg, ok, err := reloadSettings(f.base)
	if !ok || err != nil {
		return s, n, nil, p2p.CodedReason(codes.FailedPrecondition, ReasonSettingsInvalid, errors.Join(errors.New("the settings do not load"), err))
	}
	s = cfg.P2P
	var takes []p2p.Network
	for _, c := range s.Networks {
		if _, err := os.Stat(s.CAKeyPath(c)); err == nil && (id == "" || c.ID == id) {
			takes = append(takes, c)
		}
	}
	if len(takes) != 1 {
		what := "no network here takes invites"
		if id != "" {
			what = "network " + id + " does not take invites here"
		} else if len(takes) > 1 {
			what = "more than one network here takes invites: name one"
		}
		return s, n, nil, p2p.CodedReason(codes.FailedPrecondition, ReasonNoFirstKeyNetwork, errors.New(what))
	}
	n = takes[0]
	ca, _, err = p2p.LoadKey(s.CAKeyPath(n), false)
	return s, n, ca, err
}

// firstKeyText is what this machine's own files say of network n: the text without nonce and key.
func firstKeyText(s p2p.Settings, n p2p.Network) (identity.FirstKey, error) {
	_, self, err := p2p.LoadKey(s.KeyPath(n), false)
	if err != nil {
		return identity.FirstKey{}, err
	}
	l, err := openLog(s.LogPath(n), n)
	if err != nil {
		return identity.FirstKey{}, err
	}
	return identity.FirstKey{Network: n.ID, Peer: self.String(), Fingerprint: l.Fingerprint()}, nil
}

func errSignInWasOn(id string) error {
	return p2p.CodedReason(codes.FailedPrecondition, ReasonSignInOn, fmt.Errorf("sign-in was on with network %s, which has its owner's keys: set authority.member to turn it on again", id))
}

// read is the state of network n with no nonce.
func (f *firstKeys) read(s p2p.Settings, n p2p.Network) (st firstKeyState, err error) {
	text, err := firstKeyText(s, n)
	if err != nil {
		return st, err
	}
	if f.who.member() == nil {
		if was, err := signInWasOn(s, n); err != nil {
			return st, err
		} else if was {
			return st, errSignInWasOn(n.ID)
		}
	}
	st = firstKeyState{Network: text.Network, Peer: text.Peer, Fingerprint: text.Fingerprint, State: "none"}
	snap := f.who.snapshot()
	if m := f.who.member(); m != nil {
		if m.network != n.ID {
			return st, p2p.CodedReason(codes.FailedPrecondition, ReasonSignInOn, fmt.Errorf("sign-in is on with network %s", m.network))
		}
		st.State = "on"
	} else {
		g, err := p2p.LoadLogV2(s.GenesisPath(n), n.ID, nil)
		if err != nil {
			return st, err
		}
		snap = g.Snapshot()
	}
	node, err := nodeCredential(s, n)
	if err != nil {
		return st, err
	}
	for k, g := range snap.Credentials() {
		if g.Person == foundingPerson && k != string(node) {
			st.Keys = append(st.Keys, []byte(k))
		}
	}
	if len(st.Keys) > 0 && st.State == "none" {
		st.State = "waiting"
		if st.Founding, err = foundingSum(s, n); err != nil {
			return st, err
		}
	}
	return st, nil
}

// foundingSum is the SHA-256 of network n's founding file.
func foundingSum(s p2p.Settings, n p2p.Network) (string, error) {
	b, err := os.ReadFile(s.GenesisPath(n))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(b)), nil
}

func nodeCredential(s p2p.Settings, n p2p.Network) ([]byte, error) {
	k, _, err := p2p.LoadEd25519(s.KeyPath(n), false)
	if err != nil {
		return nil, err
	}
	return p2p.KeyV2(k)
}

// begin answers what a first key of the network signs. The nonce works once, for five minutes,
// and ends the one before; a network whose sign-in is on gets none.
func (f *firstKeys) begin(id string) (firstKeyState, error) {
	s, n, _, err := f.network(id)
	if err != nil {
		return firstKeyState{}, err
	}
	st, err := f.read(s, n)
	if err != nil || st.State == "on" {
		return st, err
	}
	st.Nonce = make([]byte, 32)
	_, _ = rand.Read(st.Nonce) // it does not fail
	st.Expires = f.now().Add(firstKeyLife)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state = st
	return st, nil
}

// spend takes the live nonce when it is nonce, and answers what it was given for. A nonce that
// was tried once is gone, whatever comes of it.
func (f *firstKeys) spend(nonce []byte) (firstKeyState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st := f.state
	if len(st.Nonce) == 0 || subtle.ConstantTimeCompare(st.Nonce, nonce) != 1 {
		return st, p2p.CodedReason(codes.FailedPrecondition, ReasonFirstKeyNonce, errors.New("this nonce is not the one given last, or was used: begin again"))
	}
	f.state = firstKeyState{}
	if !f.now().Before(st.Expires) {
		return st, p2p.CodedReason(codes.FailedPrecondition, ReasonFirstKeyNonce, errors.New("this nonce is older than five minutes: begin again"))
	}
	return st, nil
}

// start turns sign-in on with key as the owner's. sig is the key's signature of the text and
// nodeSig the node key's: the caller shows that it holds the one and can read the other. Both are
// checked before anything is locked or written.
func (f *firstKeys) start(ctx context.Context, nonce, key, sig, nodeSig []byte) (firstKeyState, error) {
	was, err := f.spend(nonce)
	if err != nil {
		return firstKeyState{}, err
	}
	s, n, ca, err := f.network(was.Network)
	if err != nil {
		return firstKeyState{}, err
	}
	node, err := nodeCredential(s, n)
	if err != nil {
		return firstKeyState{}, err
	}
	text := identity.FirstKey{Network: was.Network, Peer: was.Peer, Fingerprint: was.Fingerprint, Nonce: nonce, Key: key}
	if string(key) == string(node) || !text.SignedBy(key, sig) || !text.SignedBy(node, nodeSig) {
		return firstKeyState{}, p2p.CodedReason(codes.PermissionDenied, ReasonFirstKeySignature, errors.New("a signature does not hold for this network, node, log, nonce and key"))
	}
	defer lockNetwork(n.ID)()
	// Again under the lock: another call may have changed the settings meanwhile.
	if s, n, ca, err = f.network(was.Network); err != nil {
		return firstKeyState{}, err
	}
	n.Authority.Member = true
	// Admitting and removing a device wait here until sign-in is on or the start is undone.
	err = p2p.WithLogLock(s.LogPath(n), func() error {
		if was, err := signInWasOn(s, n); err != nil {
			return err
		} else if was || f.who.on() { // on: another call with the same key was first
			return errSignInWasOn(n.ID)
		}
		v1, err := openLog(s.LogPath(n), n)
		if err != nil {
			return err
		}
		err = foundNetwork(s, n, ca, v1, key)
		if err == nil {
			err = f.who.start(ctx, s, n, &firstStart{f: f, s: s, n: n, ca: ca, key: key, v1: v1})
		}
		if err == nil || errors.Is(err, errOtherFirstKey) {
			return err
		}
		if mark, merr := began(s, n); merr == nil && mark == "" {
			return err
		}
		// Whatever failed, and whatever a try before this one left: without sign-in now and at the next start.
		if terr := takeOut(f.base, s, n); terr != nil {
			return errors.Join(err, errSavedNotOn, terr)
		}
		return err
	})
	switch {
	case err == nil:
	case p2p.ReasonOf(err) == ReasonSignInOn:
		return firstKeyState{}, err
	case errors.Is(err, errOtherFirstKey):
		return firstKeyState{}, p2p.CodedReason(codes.FailedPrecondition, ReasonOtherFirstKey, err)
	case errors.Is(err, errSavedNotOn):
		return firstKeyState{}, p2p.CodedReason(codes.Internal, ReasonFirstKeySavedNotOn, err)
	default:
		return firstKeyState{}, p2p.CodedReason(codes.FailedPrecondition, ReasonFirstKeyStartFailed, err)
	}
	return f.read(s, n)
}

// discard sets the founding of a start that did not finish aside, for a key that is gone: the next
// first key begins anew. Nothing is deleted. nodeSig is the node key's signature of the network, the
// node, the founding file and the nonce. A founding sign-in was on with is refused.
func (f *firstKeys) discard(nonce, nodeSig []byte) (aside string, err error) {
	was, err := f.spend(nonce)
	if err != nil {
		return "", err
	}
	s, n, _, err := f.network(was.Network)
	if err != nil {
		return "", err
	}
	node, err := nodeCredential(s, n)
	if err != nil {
		return "", err
	}
	text := identity.FirstKeyDiscard{Network: was.Network, Peer: was.Peer, Founding: was.Founding, Nonce: nonce}
	if was.State != "waiting" || !text.SignedBy(node, nodeSig) {
		return "", p2p.CodedReason(codes.PermissionDenied, ReasonFirstKeySignature, errors.New("no start waits, or the signature does not hold for this network, node, founding and nonce"))
	}
	defer lockNetwork(n.ID)()
	if s, n, _, err = f.network(was.Network); err != nil { // again under the lock
		return "", err
	}
	err = p2p.WithLogLock(s.LogPath(n), func() error {
		if was, err := signInWasOn(s, n); err != nil {
			return err
		} else if was || f.who.on() || n.Authority.Member {
			return errSignInWasOn(n.ID)
		}
		sum, err := foundingSum(s, n)
		if err != nil {
			return err
		}
		if sum != was.Founding {
			return p2p.CodedReason(codes.FailedPrecondition, ReasonFirstKeyNonce, errors.New("the founding changed meanwhile: begin again"))
		}
		// The whole folder: the guardian's locks and the group's files belong to that founding.
		aside = s.AuthorityDir(n) + ".discarded-" + f.now().UTC().Format("20060102T150405.000Z")
		return os.Rename(s.AuthorityDir(n), aside)
	})
	return aside, err
}

// errSavedNotOn: the switch failed and the saved setting could not be taken back.
var errSavedNotOn = errors.New("sign-in is not on, and its setting could not be taken back: the next start of the gateway takes it back")

// firstStart is what a first key adds to p2pRuntime.turnOn; nil is a start with no key.
type firstStart struct {
	f   *firstKeys
	s   p2p.Settings
	n   p2p.Network
	ca  crypto.PrivKey
	key []byte
	v1  *p2p.Log // the member log the founding carries
}

func (b *firstStart) personKey() []byte {
	if b == nil {
		return nil
	}
	return b.key
}

// commit runs once the service of m is ready and before the gateway asks it: it brings over the
// devices that came by the network meanwhile and saves the setting. The mark says starting from
// before the setting is saved until after it, and on before the switch, so a gateway that is cut in
// between starts without sign-in, and one whose sign-in was on never does.
func (b *firstStart) commit(ctx context.Context, nd *p2p.Node, m *member) error {
	if b == nil {
		return nil
	}
	members, err := b.carry(ctx, nd, m)
	if err != nil {
		return err
	}
	// The result, whatever way it came: nobody removed is let in, and the key is the owner's.
	if err := authority.Carries(m.log, members, foundingPerson, b.key, time.Now()); err != nil {
		return fmt.Errorf("%w; put the member log of network %s back, or set this founding aside with `ahto identity first-key --discard` and begin again with the devices the member log names now", err, b.n.ID)
	}
	if err := markBegan(b.s, b.n, beganStarting); err != nil {
		return err
	}
	if err := saveAuthority(b.f.base, b.n.ID, true); err != nil {
		return err
	}
	return markBegan(b.s, b.n, beganOn)
}

// carry repeats the founding with what the member log took in from the network since, until the
// two agree and the group's log holds the founding, and answers the members it then has. The file is locked, so entries come only into the
// node's own copy.
func (b *firstStart) carry(ctx context.Context, nd *p2p.Node, m *member) ([]p2p.Member, error) {
	last := b.v1
	for {
		f, err := p2p.LoadLogV2(b.s.GenesisPath(b.n), b.n.ID, nil)
		if err != nil {
			return nil, err
		}
		m.group.Genesis(f)
		if err := b.holds(ctx, m, f); err != nil {
			return nil, err
		}
		if _, err := nd.ReloadLog(); err != nil { // so the node's copy lacks nothing the file has
			// The start read and checked this file under the same lock: an entry that does not fit is another log's.
			if errors.Is(err, p2p.ErrFork) || errors.Is(err, p2p.ErrDiverged) || errors.Is(err, p2p.ErrBadEntry) {
				err = fmt.Errorf("the member log file of network %s is not the one this node runs with: put it back, or start the gateway again to go on with this one: %w", b.n.ID, err)
			}
			return nil, err
		}
		now := nd.Log()
		if now == nil {
			return last.Members(), nil
		}
		_, had := last.Head()
		if _, has := now.Head(); has == had {
			return last.Members(), nil
		}
		copied := p2p.NewLog(b.n.ID, nil)
		if _, err := copied.Merge(now.Since(0)); err != nil {
			return nil, err
		}
		if err := foundNetwork(b.s, b.n, b.ca, copied, b.key); err != nil {
			return nil, err
		}
		last = copied
	}
}

// holds waits until the group's log holds the founding f. A group that wrote an entry of its own
// after an earlier try, a certificate or a checkpoint, went another way than a founding with entries
// added since: it never takes them, and sign-in would go on with the devices of that earlier try.
func (b *firstStart) holds(ctx context.Context, m *member, f *p2p.LogV2) error {
	for {
		n := min(m.log.Len(), f.Len())
		ours, _ := m.log.HeadAt(n)
		if want, _ := f.HeadAt(n); n > 0 && ours != want {
			return fmt.Errorf("the start before this one went on after its founding, so the devices of network %s cannot be brought up to date in it: set it aside with `ahto identity first-key --discard` and begin again", b.n.ID)
		}
		if n == f.Len() {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the devices of network %s were not carried over in time: %w", b.n.ID, ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// saveAuthority sets authority.member of network id in the saved settings file, or takes it out.
func saveAuthority(ctx context.Context, id string, on bool) error {
	what, entry := "turn the network's sign-in on", map[string]any{"id": id, "authority": map[string]any{"member": true}}
	if !on {
		what, entry = "take the network's sign-in back", map[string]any{"id": id}
	}
	_, err := editNetworks(ctx, what, entry, false, nil, func(list []any) ([]any, error) {
		for _, it := range list {
			m, ok := it.(map[string]any)
			if !ok || m["id"] != id {
				continue
			}
			a, _ := m["authority"].(map[string]any)
			switch {
			case on && a == nil:
				m["authority"] = map[string]any{"member": true}
			case on:
				a["member"] = true
			default:
				delete(a, "member")
				if len(a) == 0 {
					delete(m, "authority")
				}
			}
			return list, nil
		}
		return nil, p2p.CodedReason(codes.FailedPrecondition, ReasonNetworkNotSaved, fmt.Errorf("p2p: network %s is not in the saved settings file; set authority.member in the config by hand", id))
	})
	return err
}

// firstKeyOps gives o the calls that turn sign-in on with a first key.
func firstKeyOps(ctx context.Context, who *signIn, o p2p.Ops) p2p.Ops {
	f := newFirstKeys(ctx, who)
	o.BeginFirstKey = func(_ context.Context, r *p2pv1.BeginFirstKeyRequest) (*p2pv1.BeginFirstKeyResponse, error) {
		st, err := f.begin(r.GetNetwork())
		if err != nil {
			return nil, err
		}
		res := &p2pv1.BeginFirstKeyResponse{Network: st.Network, PeerId: st.Peer, Fingerprint: st.Fingerprint, Nonce: st.Nonce, Keys: st.Keys, FoundingSha256: st.Founding,
			State: p2pv1.FirstKeyState(p2pv1.FirstKeyState_value["FIRST_KEY_STATE_"+strings.ToUpper(st.State)])}
		if st.Nonce != nil {
			res.ExpiresAt = timestamppb.New(st.Expires)
		}
		return res, nil
	}
	o.FinishFirstKey = func(ctx context.Context, r *p2pv1.FinishFirstKeyRequest) (*p2pv1.FinishFirstKeyResponse, error) {
		st, err := f.start(ctx, r.GetNonce(), r.GetKey(), r.GetSignature(), r.GetNodeSignature())
		if err != nil {
			return nil, err
		}
		return &p2pv1.FinishFirstKeyResponse{Network: st.Network, SignInFingerprint: who.member().log.Fingerprint(), Keys: st.Keys}, nil
	}
	o.DiscardFirstKey = func(_ context.Context, r *p2pv1.DiscardFirstKeyRequest) (*p2pv1.DiscardFirstKeyResponse, error) {
		aside, err := f.discard(r.GetNonce(), r.GetNodeSignature())
		if err != nil {
			return nil, err
		}
		return &p2pv1.DiscardFirstKeyResponse{SetAside: aside}, nil
	}
	return o
}

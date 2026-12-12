package authority

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/raft"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/inorbithr/ahto/src/internal/tick"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/safego"
)

// Group is a running authority group whose FSM is a membership log.
type Group struct {
	*raft.Raft
	root, snapRoot *os.Root
	store          *Store
	log            *p2p.LogV2
	stop, done     chan struct{}
	closed         sync.Once
	renewing       atomic.Pointer[renewer]
	checkpointing  atomic.Pointer[checkpointer]
	openRequests   atomic.Pointer[func() bool] // true while a request waits for log time; see Tick
	founding       atomic.Pointer[p2p.LogV2]
}

// renewer is what the leader renews the certificate with: the co-sign client, the node key
// that signs the epoch entry, and the guardian in this process, nil when there is none.
type renewer struct {
	ly    *Layer
	key   ed25519.PrivateKey
	local *Guardian
}

// Open starts the group stored in dir with log as its FSM. A new dir is bootstrapped with
// voters, the same list on every voter, or waits for a leader to add it when voters is
// empty; a stored one restores its latest snapshot and log.
// log must be empty: Raft replays into it.
func Open(dir string, conf *raft.Config, trans raft.Transport, voters []raft.Server, log *p2p.LogV2) (*Group, error) {
	if err := os.MkdirAll(filepath.Join(dir, "snapshots"), 0o700); err != nil {
		return nil, err
	}
	g := &Group{log: log}
	// The log keeps its raw entries beside the group's files, not in the heap.
	if err := log.Spill(filepath.Join(dir, "entries")); err != nil {
		return nil, err
	}
	var err error
	if g.root, err = os.OpenRoot(dir); err == nil {
		if g.snapRoot, err = g.root.OpenRoot("snapshots"); err == nil {
			err = g.start(conf, trans, voters, newMarker(g.root, log.Network(), string(conf.LocalID), slog.Default()))
		}
	}
	if err != nil {
		return nil, errors.Join(err, g.Close())
	}
	g.stop, g.done = make(chan struct{}), make(chan struct{})
	safego.Go("p2p group", func() { g.run(conf.HeartbeatTimeout) })
	return g, nil
}

// Renew makes this node, while it leads, renew the certificate on its own before not_after:
// see renew. ly is the node's layer, local the guardian in its process or nil.
func (g *Group) Renew(ly *Layer, local *Guardian) error {
	key, err := hostKey(ly.h)
	if err != nil {
		return err
	}
	g.renewing.Store(&renewer{ly: ly, key: key, local: local})
	return nil
}

// checkpointer is what the leader issues signed checkpoints with: the CA's key, and how many
// entries may pass between two checkpoints.
type checkpointer struct {
	key   crypto.Signer
	every uint64
}

// Checkpoints makes this node, while it leads, append a CA-signed checkpoint entry once every
// entries have passed since the last, signed with key, the CA's key (see Checkpoint). The
// CA key is usually offline and a node's write key is a delegate, so only a process that
// holds the CA key calls this; every other node never issues one. Zero entries turns it off.
func (g *Group) Checkpoints(key crypto.Signer, every uint64) {
	if key == nil || every == 0 {
		g.checkpointing.Store(nil)
		return
	}
	g.checkpointing.Store(&checkpointer{key: key, every: every})
}

// TickEvery is how long the log may go with no entry while a request is open before the leader
// that holds the CA key appends a checkpoint, so log time keeps moving and an open request
// expires (RFC 0050, Phase 2 step 1). It is the existing checkpoint cadence with one more
// reason to run, not a second ticker.
const TickEvery = 15 * time.Minute

// OpenRequests sets open, which says whether a request is open: while it is, run appends a
// checkpoint when the newest entry is TickEvery old, whatever Checkpoints' count says. It
// does nothing on a node with no checkpointer. No request kind exists in the log yet, so
// nothing sets it.
func (g *Group) OpenRequests(open func() bool) {
	if open == nil {
		g.openRequests.Store(nil)
		return
	}
	g.openRequests.Store(&open)
}

// tickDue says whether the log has been quiet for TickEvery while a request is open.
func (g *Group) tickDue(now time.Time) bool {
	open := g.openRequests.Load()
	return open != nil && (*open)() && now.Sub(g.log.LastTime()) >= TickEvery
}

// Checkpoint appends one CA-signed checkpoint entry, signed with key, to the group's log, on
// the leader: the entry commits the group to the state now, so a node with no marker can
// start from it (RFC 0014, "Signed checkpoint entry"). It is what an admin command that
// holds the CA key calls, and what the schedule of Checkpoints calls. p2p.ErrFork means
// another entry took its place and the caller asks again.
func (g *Group) Checkpoint(key crypto.Signer, timeout time.Duration) error {
	d, _ := g.log.CheckpointDraft()
	_, err := g.Add(key, d, timeout)
	return err
}

// CommitSigned commits raw, an entry a key kept off this node signed on another machine from
// LogV2.Unsigned (p2p.SignOffline), through the group, on the leader:
// the key never reaches this node. It takes only the kinds the caller lists, a checkpoint
// for the checkpoint command, a delegation or a rekey proof for the rekey command; any other
// kind is refused. p2p.ErrFork or p2p.ErrGap means another entry took its index and a new
// draft is needed.
func (g *Group) CommitSigned(raw []byte, timeout time.Duration, kinds ...byte) error {
	if e, err := p2p.ParseV2(raw); err != nil || !slices.Contains(kinds, e.Kind) {
		return fmt.Errorf("%w: not an entry of a kind this call takes", p2p.ErrBadEntry)
	}
	return g.commit(raw, timeout)
}

// Genesis gives the group its founding log, what `ahto p2p ca init` wrote: while this node
// leads and the group's log is a prefix of f, it commits f's entries the log lacks, so a
// network founded on one node starts with no step by hand. A log that went another way is
// left alone.
func (g *Group) Genesis(f *p2p.LogV2) { g.founding.Store(f) }

// found commits f's entries past the log's while the log is f's prefix. It stops at the
// first failure, which the next tick retries.
func (g *Group) found(f *p2p.LogV2, timeout time.Duration) error {
	n := g.log.Len()
	if h, ok := f.HeadAt(n); !ok || h != g.log.Head() {
		return nil
	}
	for _, raw := range f.Since(n) {
		if err := g.commit(raw, timeout); err != nil {
			return err
		}
	}
	return nil
}

// hostKey is h's libp2p key as an Ed25519 key, the node key that signs log entries.
func hostKey(h host.Host) (ed25519.PrivateKey, error) {
	return p2p.Ed25519(h.Peerstore().PrivKey(h.ID()))
}

// run commits the founding log, brings raft's configuration to the certificate's group, one
// change per heartbeat timeout, and renews the certificate when it is due and issues a signed
// checkpoint when one is due, while this node leads.
func (g *Group) run(every time.Duration) {
	defer close(g.done)
	tick.Until(context.Background(), every, g.stop, func(context.Context) bool {
		if g.State() == raft.Leader {
			if f := g.founding.Load(); f != nil {
				_ = g.found(f, cosignWait)
			}
			snap := g.log.Snapshot()
			c := snap.Cert()
			_ = g.follow(c, every)
			if r := g.renewing.Load(); r != nil {
				_ = g.renew(r, c, snap.CertStale())
			}
			if cp := g.checkpointing.Load(); cp != nil && (g.log.CheckpointAge() >= cp.every || g.tickDue(time.Now())) {
				_ = g.Checkpoint(cp.key, cosignWait)
			}
		}
		return true
	})
}

// due says whether certificate c is renewed at now: at once when stale (the guardian set
// changed after it was made), else once the wall clock moved p2p.WallSkew ahead reaches half
// of p2p.EpochLifetime before c's not_after. Never before the first certificate.
func due(c p2p.Cert, stale bool, now time.Time) bool {
	if c.Epoch == 0 {
		return false
	}
	return stale || now.Add(p2p.WallSkew+p2p.EpochLifetime/2).Unix() >= c.NotAfter
}

// renew commits c's renewal, Cert.Renewal at now, once due says so: it collects k guardian
// signatures of the set in force now, guardian i at the peer of its key, and adds the epoch entry signed by r's node
// key. Before then, or before the first certificate, it does nothing. Any failure is
// retried on the next tick with the same body, which a guardian that locked it signs again.
func (g *Group) renew(r *renewer, c p2p.Cert, stale bool) error {
	now := time.Now()
	if !due(c, stale, now) {
		return nil
	}
	body, err := c.Renewal(now.Unix())
	if err != nil {
		return err
	}
	keys, _ := g.log.Snapshot().Guardians()
	ids := make([]peer.ID, len(keys)/ed25519.PublicKeySize)
	for i := range ids {
		ids[i] = p2p.KeyID(keys[i*ed25519.PublicKeySize : (i+1)*ed25519.PublicKeySize])
	}
	signed, err := r.ly.Cosign(body, ids, r.local, cosignWait)
	if err != nil {
		return err
	}
	_, err = g.Add(r.key, p2p.Draft{Kind: p2p.KindEpoch, F: [][]byte{signed}}, cosignWait)
	return err
}

// follow makes one change toward a raft configuration of exactly c's group keys: it adds the
// first key raft lacks, else removes the first server c does not name. Adding first keeps
// the quorum's size while a voter is swapped. Before the first certificate, or once the two
// agree, it does nothing, so it is safe to call again after any failure.
func (g *Group) follow(c p2p.Cert, timeout time.Duration) error {
	if c.Epoch == 0 {
		return nil
	}
	f := g.GetConfiguration()
	if err := f.Error(); err != nil {
		return err
	}
	servers := f.Configuration().Servers
	for k := c.Keys; len(k) >= ed25519.PublicKeySize; k = k[ed25519.PublicKeySize:] {
		id := raft.ServerID(p2p.KeyID(k[:ed25519.PublicKeySize]).String())
		if !slices.ContainsFunc(servers, func(s raft.Server) bool { return s.ID == id }) {
			return g.AddVoter(id, raft.ServerAddress(id), 0, timeout).Error()
		}
	}
	for _, s := range servers {
		if id, err := peer.Decode(string(s.ID)); err != nil || !c.Holds(id) {
			return g.RemoveServer(s.ID, 0, timeout).Error()
		}
	}
	return nil
}

func (g *Group) start(conf *raft.Config, trans raft.Transport, voters []raft.Server, mark *marker) error {
	snaps, err := OpenSnapshots(g.snapRoot)
	if err != nil {
		return err
	}
	if g.store, err = OpenStore(g.root); err != nil {
		return err
	}
	if len(voters) > 0 {
		err = raft.BootstrapCluster(conf, g.store, g.store, snaps, trans, raft.Configuration{Servers: voters})
		if err != nil && !errors.Is(err, raft.ErrCantBootstrap) {
			return err
		}
	}
	// NewRaft restores the newest snapshot before it returns, and that Restore takes the
	// trust. A snapshot installed from the leader later is checked in full.
	t := mark.trust()
	g.log.TrustNext(t)
	g.log.CheckpointNext(mark.checkpoint(t))
	g.log.SignedNext(readSigned(g.root, slog.Default()))
	g.log.OnSigned(func(c p2p.Checkpoint) { writeSigned(g.root, c) })
	g.Raft, err = raft.NewRaft(conf, FSM{Log: g.log, mark: mark, root: g.root}, g.store, g.store, snaps, trans)
	g.log.TrustNext(nil)
	g.log.CheckpointNext(nil)
	g.log.SignedNext(nil)
	if err == nil {
		mark.started(t, g.log.Trusted(), g.log.Started())
	}
	return err
}

// Close shuts the group down and closes its files. A second call does nothing.
func (g *Group) Close() (err error) {
	g.closed.Do(func() {
		if g.Raft != nil {
			err = g.Shutdown().Error()
		}
		if g.stop != nil {
			close(g.stop)
			<-g.done
		}
		err = errors.Join(err, g.log.Close())
		if g.store != nil {
			err = errors.Join(err, g.store.Close())
		}
		for _, r := range []*os.Root{g.snapRoot, g.root} {
			if r != nil {
				err = errors.Join(err, r.Close())
			}
		}
	})
	return err
}

// Add signs d with key as the next entry of the log and commits it through the group, on
// the leader. It answers the committed entry, or its refusal, or p2p.ErrFork (p2p.ErrGap
// for a log ahead of the group) when another entry committed at its index first and d must
// be signed again. Every commit path refuses a time past now and p2p.WallSkew (commit), the only way an entry reaches the group's log.
func (g *Group) Add(key crypto.Signer, d p2p.Draft, timeout time.Duration) ([]byte, error) {
	raw, err := g.log.Seal(key, d)
	if err != nil {
		return nil, err
	}
	if err := g.commit(raw, timeout); err != nil {
		return nil, err
	}
	return raw, nil
}

// commit applies the sealed entry raw through the group and answers its refusal. It is the
// one place every path (Add, CommitSigned, the founding log) passes, so it holds the wall
// clock bound: a time past now and p2p.WallSkew is refused, because the log takes no entry
// dated before the last, and one dated ahead would hold back every entry after it and let
// a leaked CA run a guardian's open rekey out of time.
func (g *Group) commit(raw []byte, timeout time.Duration) error {
	e, err := p2p.ParseV2(raw)
	if err != nil {
		return fmt.Errorf("%w: %w", p2p.ErrBadEntry, err)
	}
	if p2p.TimeAhead(e.Time) {
		return fmt.Errorf("%w: time %d is past now and %v", p2p.ErrBadEntry, e.Time, p2p.WallSkew)
	}
	f := g.Apply(raw, timeout)
	if err := f.Error(); err != nil {
		return err
	}
	err, _ = f.Response().(error)
	return err
}

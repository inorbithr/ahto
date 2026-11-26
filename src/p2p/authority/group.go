package authority

import (
	"crypto"
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/hashicorp/raft"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/0x19/ahto/src/p2p"
)

// Group is a running authority group whose FSM is a membership log.
type Group struct {
	*raft.Raft
	root, snapRoot *os.Root
	store          *Store
	log            *p2p.LogV2
	stop, done     chan struct{}
	closed         sync.Once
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
	var err error
	if g.root, err = os.OpenRoot(dir); err == nil {
		if g.snapRoot, err = g.root.OpenRoot("snapshots"); err == nil {
			err = g.start(conf, trans, voters)
		}
	}
	if err != nil {
		return nil, errors.Join(err, g.Close())
	}
	g.stop, g.done = make(chan struct{}), make(chan struct{})
	go g.run(conf.HeartbeatTimeout)
	return g, nil
}

// run brings raft's configuration to the certificate's group, one change per heartbeat
// timeout, while this node leads.
func (g *Group) run(every time.Duration) {
	defer close(g.done)
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-g.stop:
			return
		case <-t.C:
		}
		if g.State() == raft.Leader {
			_ = g.follow(g.log.Snapshot().Cert(), every)
		}
	}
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

func (g *Group) start(conf *raft.Config, trans raft.Transport, voters []raft.Server) error {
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
	g.Raft, err = raft.NewRaft(conf, FSM{Log: g.log}, g.store, g.store, snaps, trans)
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
// the leader. It answers the entry's refusal, or ErrGap when another entry committed first
// and d must be signed again. A time past now and p2p.WallSkew is refused: the log takes no
// entry dated before the last, so one dated ahead would hold back every entry after it.
func (g *Group) Add(key crypto.Signer, d p2p.Draft, timeout time.Duration) error {
	if d.Time > uint64(time.Now().Add(p2p.WallSkew).Unix()) {
		return fmt.Errorf("%w: time %d is past now and %v", p2p.ErrBadEntry, d.Time, p2p.WallSkew)
	}
	raw, err := g.log.Seal(key, d)
	if err != nil {
		return err
	}
	return g.commit(raw, timeout)
}

// commit applies the sealed entry raw through the group and answers its refusal.
func (g *Group) commit(raw []byte, timeout time.Duration) error {
	f := g.Apply(raw, timeout)
	if err := f.Error(); err != nil {
		return err
	}
	err, _ := f.Response().(error)
	return err
}

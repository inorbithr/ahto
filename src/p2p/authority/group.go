package authority

import (
	"crypto"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/hashicorp/raft"

	"github.com/0x19/ahto/src/p2p"
)

// Group is a running authority group whose FSM is a membership log.
type Group struct {
	*raft.Raft
	root, snapRoot *os.Root
	store          *Store
	log            *p2p.LogV2
}

// Open starts the group stored in dir with log as its FSM. A new dir is bootstrapped with
// voters, the same list on every voter; a stored one restores its latest snapshot and log.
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
	return g, nil
}

func (g *Group) start(conf *raft.Config, trans raft.Transport, voters []raft.Server) error {
	snaps, err := OpenSnapshots(g.snapRoot)
	if err != nil {
		return err
	}
	if g.store, err = OpenStore(g.root); err != nil {
		return err
	}
	err = raft.BootstrapCluster(conf, g.store, g.store, snaps, trans, raft.Configuration{Servers: voters})
	if err != nil && !errors.Is(err, raft.ErrCantBootstrap) {
		return err
	}
	g.Raft, err = raft.NewRaft(conf, FSM{Log: g.log}, g.store, g.store, snaps, trans)
	return err
}

// Close shuts the group down and closes its files.
func (g *Group) Close() error {
	var err error
	if g.Raft != nil {
		err = g.Shutdown().Error()
	}
	if g.store != nil {
		err = errors.Join(err, g.store.Close())
	}
	for _, r := range []*os.Root{g.snapRoot, g.root} {
		if r != nil {
			err = errors.Join(err, r.Close())
		}
	}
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

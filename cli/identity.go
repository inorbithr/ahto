package cli

import (
	"io"
	"path/filepath"
	"time"

	"github.com/hashicorp/raft"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/0x19/ahto/src/identity"
	"github.com/0x19/ahto/src/p2p"
	"github.com/0x19/ahto/src/p2p/authority"
)

// member is the gateway's identity (RFC 0014): the identity service over the network's v2
// membership log, and the authority group that commits that log. close shuts all of it
// down.
type member struct {
	svc   *identity.Service
	log   *p2p.LogV2
	group *authority.Group
	owner []byte // the node key, tagged: the one key `ahto ui` mints a one-time code with
	close func()
}

// authorityMember is the identity of network n on node nd, nil (identity off) unless n's
// authority.member is set: then this node is a voter of the network's authority group,
// bootstrapped with authority.voters (this node alone by default), and its gateway serves
// sign-in and asks every caller for a session.
func authorityMember(s p2p.Settings, n p2p.Network, nd *p2p.Node) (*member, error) {
	if !n.Authority.Member {
		return nil, nil
	}
	nk, err := p2p.Ed25519(nd.Host().Peerstore().PrivKey(nd.ID()))
	if err != nil {
		return nil, err
	}
	owner, err := p2p.KeyV2(nk)
	if err != nil {
		return nil, err
	}
	var ca []byte
	if n.CA != "" {
		pub, err := p2p.ParseCA(n.CA)
		if err != nil {
			return nil, err
		}
		ca = append([]byte{p2p.KeyEd25519}, pub...)
	}
	boot := []peer.ID{nd.ID()}
	if len(n.Authority.Voters) > 0 {
		boot = boot[:0]
		for _, v := range n.Authority.Voters {
			id, err := peer.Decode(v)
			if err != nil {
				return nil, err
			}
			boot = append(boot, id)
		}
	}
	voters := make([]raft.Server, len(boot))
	for i, id := range boot {
		voters[i] = raft.Server{ID: raft.ServerID(id.String()), Address: raft.ServerAddress(id.String())}
	}
	log := p2p.NewLogV2(n.ID, ca, nil)
	ly, err := authority.Listen(nd.Host(), n.ID, log, boot...)
	if err != nil {
		return nil, err
	}
	conf := raft.DefaultConfig()
	conf.LocalID = raft.ServerID(nd.ID().String())
	conf.LogOutput = io.Discard
	tr := raft.NewNetworkTransport(ly, 3, 2*time.Second, io.Discard)
	dir := s.AuthorityDir(n)
	g, err := authority.Open(filepath.Join(dir, "raft"), conf, tr, voters, log)
	if err != nil {
		_ = tr.Close()
		return nil, err
	}
	le := authority.StartLease(g, ly, 0, nil)
	stop := func() { le.Close(); _ = g.Close(); _ = tr.Close() }
	if err := g.Renew(ly, nil); err != nil {
		stop()
		return nil, err
	}
	svc, err := identity.New(filepath.Join(dir, "sessions"), log, le)
	if err != nil {
		stop()
		return nil, err
	}
	return &member{svc: svc, log: log, group: g, owner: owner, close: func() { stop(); _ = svc.Close() }}, nil
}

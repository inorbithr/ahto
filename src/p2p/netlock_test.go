package p2p

import (
	"sync"
	"testing"
)

// TestSetPeersWhileSaving: a config reload swaps the network's lists while the node saves its
// addresses, its last-seen times and its log on its own clock. The race detector fails this test
// when one of them reads the network without the lock.
func TestSetPeersWhileSaving(t *testing.T) {
	m := newRelayMesh(t, nil)
	nd := m.mem
	n := nd.network()
	n.Bootstrap = nil
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			nd.SetPeers(n) // before the look at stop: the saves may be over before the first turn
			select {
			case <-stop:
				return
			default:
			}
		}
	})
	for range 50 {
		nd.loadAddrs()
		nd.saveAddrs()
		nd.loadSeen()
		nd.saveSeen()
		if err := nd.saveLog(); err != nil {
			t.Error(err)
		}
		if _, err := nd.ReloadLog(); err != nil {
			t.Error(err)
		}
		_ = nd.Self()
	}
	close(stop)
	wg.Wait()
	if got := nd.network(); got.ID != n.ID || len(got.Bootstrap) != 0 {
		t.Errorf("network after the reload = %+v", got)
	}
}

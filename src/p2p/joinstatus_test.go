package p2p

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
)

// noted gives the joiner's JoinStatus a pending request to ask the admin about, without an
// announce (so the admin holds no join stream of its own).
func (r *pairRig) noted(t *testing.T) {
	t.Helper()
	r.connect(t)
	r.joiner.noteAnnounce(JoinResult{Code: "123456", Admin: r.admin.ID()}, time.Time{})
}

// A wire answer of admitted is refused: an admitted peer is no pairing peer, so only the
// joiner's own log may say it. The state stays pending and the check is spent.
func TestJoinStatusRefusesWireAdmitted(t *testing.T) {
	r := newPairRig(t)
	r.live(t, iid(1), time.Hour)
	r.admin.h.SetStreamHandler(r.admin.pair.join, func(st network.Stream) {
		defer func() { _ = st.Close() }()
		_, _ = ReadFrame(st, JoinReadLimit)
		_ = writeStatus(st, 0, []byte{byte(JoinAdmitted)})
	})
	r.noted(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	st, _, _, _, checked := r.joiner.JoinStatus(ctx)
	if st != JoinPending || checked.IsZero() {
		t.Fatalf("a wire admitted gave %v (checked %v), want pending after a spent check", st, checked)
	}
	if _, err := r.joiner.queryJoin(ctx, r.joiner.h.Peerstore().PeerInfo(r.admin.ID())); err == nil {
		t.Error("queryJoin took a wire admitted")
	}
}

// A status query in flight holds no lock: a second status and a new announce's record both
// return while the admin has not answered yet.
func TestJoinStatusDoesNotHoldLockDuringQuery(t *testing.T) {
	r := newPairRig(t)
	r.live(t, iid(1), time.Hour)
	in, release := make(chan struct{}), make(chan struct{})
	var once sync.Once // a later query (the last JoinStatus asks again) reaches the handler too
	r.admin.h.SetStreamHandler(r.admin.pair.join, func(st network.Stream) {
		defer func() { _ = st.Close() }()
		_, _ = ReadFrame(st, JoinReadLimit)
		once.Do(func() { close(in) })
		<-release
		_ = writeStatus(st, 0, []byte{byte(JoinPending)})
	})
	r.noted(t)
	done := make(chan JoinState, 1)
	go func() { st, _, _, _, _ := r.joiner.JoinStatus(t.Context()); done <- st }()
	<-in
	quick := make(chan struct{})
	go func() {
		defer close(quick)
		if st, _, _, _, _ := r.joiner.JoinStatus(t.Context()); st != JoinPending { // asks nothing: checked is set
			t.Errorf("second status %v", st)
		}
		r.joiner.noteAnnounce(JoinResult{Code: "654321", Admin: r.admin.ID()}, time.Time{})
	}()
	select {
	case <-quick:
	case <-time.After(3 * time.Second):
		t.Fatal("JoinStatus or noteAnnounce blocked behind the query in flight")
	}
	close(release)
	if st := <-done; st != JoinPending {
		t.Errorf("first status %v", st)
	}
	if _, code, _, _, _ := r.joiner.JoinStatus(t.Context()); code != "654321" {
		t.Errorf("the new announce was overwritten by the old query: code %q", code)
	}
}

// The query closes only connections with no stream but a finished join stream: a stream the
// admin opened to this node for other work survives the query, and the query still gets its
// answer. The check is made while the admin holds its answer back: once the answer is read, the
// admin ends the exchange and closes its pairing connection (handleJoin's finish), which is the
// admin's doing and no proof about the query, so a check made after JoinStatus returned raced it.
func TestJoinStatusKeepsOtherStreamsToAdmin(t *testing.T) {
	r := newPairRig(t)
	r.live(t, iid(1), time.Hour)
	const keep = "/test/keep/1.0.0"
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	r.joiner.h.SetStreamHandler(keep, func(st network.Stream) { <-hold; _ = st.Reset() })
	in, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	r.admin.h.SetStreamHandler(r.admin.pair.join, func(st network.Stream) {
		defer func() { _ = st.Close() }()
		_, _ = ReadFrame(st, JoinReadLimit)
		once.Do(func() { close(in) })
		<-release
		_ = writeStatus(st, 0, []byte{byte(JoinExpired)}) // the admin lists no request of this joiner
	})
	r.noted(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	other, err := r.admin.h.NewStream(ctx, r.joiner.ID(), keep)
	if err != nil {
		t.Skipf("no admin-opened stream on this build: %v", err)
	}
	_, _ = other.Write([]byte("x"))
	conn := other.Conn()
	testwaitConn(t, r.joiner, r.admin.ID(), keep)
	done := make(chan JoinState, 1)
	go func() { st, _, _, _, _ := r.joiner.JoinStatus(ctx); done <- st }()
	select {
	case <-in: // the query has closed its idle connections and its stream reached the admin
	case <-ctx.Done():
		t.Fatal("the query never reached the admin")
	}
	if conn.IsClosed() {
		t.Fatal("the query closed a connection that carries another stream")
	}
	close(release)
	if st := <-done; st != JoinExpired {
		t.Errorf("state %v, want expired from the admin's answer", st)
	}
}

// testwaitConn waits until the joiner sees the stream protocol on its connection to id.
func testwaitConn(t *testing.T, nd *Node, id peer.ID, proto string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, c := range nd.h.Network().ConnsToPeer(id) {
			for _, s := range c.GetStreams() {
				if string(s.Protocol()) == proto {
					return
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the stream never reached the joiner")
}

package peerconn

import (
	"errors"
	"sync"
	"testing"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
)

// fakeConn and fakeStream give Wrap what it touches: the remote peer, Read, Write and Reset.
type fakeConn struct {
	network.Conn
	id peer.ID
}

func (c fakeConn) RemotePeer() peer.ID { return c.id }

type fakeStream struct {
	network.Stream
	id     peer.ID
	reads  int
	writes int
	reset  int
}

func (s *fakeStream) Conn() network.Conn { return fakeConn{id: s.id} }
func (s *fakeStream) Read(b []byte) (int, error) {
	s.reads++
	return copy(b, "ok"), nil
}
func (s *fakeStream) Write(b []byte) (int, error) { s.writes++; return len(b), nil }
func (s *fakeStream) Reset() error                { s.reset++; return nil }

func TestAllowedPassesThrough(t *testing.T) {
	s := &fakeStream{id: "peer-a"}
	c := Wrap(s, func(id peer.ID) bool { return id == "peer-a" })
	if n, err := c.Write([]byte("hello")); n != 5 || err != nil {
		t.Fatalf("write = %d, %v", n, err)
	}
	if n, err := c.Read(make([]byte, 8)); n != 2 || err != nil {
		t.Fatalf("read = %d, %v", n, err)
	}
	if s.reset != 0 {
		t.Errorf("an allowed peer's stream was reset %d times", s.reset)
	}
}

func TestDeniedWriteResetsStreamAndDeniesOnce(t *testing.T) {
	s := &fakeStream{id: "peer-a"}
	var once sync.Once
	var denied int
	c := Wrap(s, func(peer.ID) bool {
		once.Do(func() { denied++ })
		return false
	})
	for range 3 {
		if _, err := c.Write([]byte("x")); !errors.Is(err, network.ErrReset) {
			t.Fatalf("write error = %v, want ErrReset", err)
		}
	}
	if s.writes != 0 {
		t.Errorf("%d writes reached the stream", s.writes)
	}
	if s.reset == 0 {
		t.Error("the stream was not reset")
	}
	if denied != 1 {
		t.Errorf("deny callback ran %d times, want 1", denied)
	}
}

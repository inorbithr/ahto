package cli

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/task"
)

// The task store checks a forget event with the key a peer id holds: the one LoadKey makes.
func TestVerifyPeer(t *testing.T) {
	key, id, err := p2p.LoadKey(filepath.Join(t.TempDir(), "p2p", "node.key"), true)
	if err != nil {
		t.Fatal(err)
	}
	_, other, err := p2p.LoadKey(filepath.Join(t.TempDir(), "p2p", "node.key"), true)
	if err != nil {
		t.Fatal(err)
	}
	msg := []byte("an op id")
	sig, err := key.Sign(msg)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyPeer(id.String(), msg, sig); err != nil {
		t.Errorf("the node's own signature: %v", err)
	}
	for name, err := range map[string]error{
		"another node": verifyPeer(other.String(), msg, sig),
		"other words":  verifyPeer(id.String(), []byte("another id"), sig),
		"no signature": verifyPeer(id.String(), msg, nil),
	} {
		if err == nil || errors.Is(err, task.ErrNoKey) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, id := range []string{"local-0123456789abcdef0123", "", "x"} {
		if err := verifyPeer(id, msg, sig); !errors.Is(err, task.ErrNoKey) {
			t.Errorf("%q: %v, want ErrNoKey", id, err)
		}
	}
}

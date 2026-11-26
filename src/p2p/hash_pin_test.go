package p2p

import "testing"

// An entry's hash chains the membership log: saved logs break if the value moves.
func TestEntryHashPinned(t *testing.T) {
	if got, want := (Entry{Action: ActAdmit, Peer: "p", Name: "n"}).hash(), "68e1bdfe2f6d6fc29f08f38f38a65d96e53dd084d67d70d00aac181485f44805"; got != want {
		t.Errorf("hash = %s, want %s", got, want)
	}
}

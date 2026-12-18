package p2p

import "testing"

// A node whose log has no entries yet has a nil snapshot; its readers answer "none".
func TestNilSnapshotInvites(t *testing.T) {
	var s *Snapshot
	if _, ok := s.Invite([32]byte{1}); ok {
		t.Error("a nil snapshot has an invite")
	}
	if got := s.Invites(); got != nil {
		t.Errorf("a nil snapshot lists invites: %v", got)
	}
	if s.CertStale() || s.HasLinks() {
		t.Error("a nil snapshot reads as stale or linked")
	}
}

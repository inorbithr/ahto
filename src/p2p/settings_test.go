package p2p

import (
	"slices"
	"testing"
)

// The phone link capabilities follow the real switches and say nothing while p2p or the link is off.
func TestSettingsCapabilities(t *testing.T) {
	var s Settings
	if got := s.Capabilities(); got != nil {
		t.Errorf("zero settings: %v", got)
	}
	s.Phone.Enabled = true
	if got := s.Capabilities(); got != nil {
		t.Errorf("link on, p2p off: %v", got)
	}
	s.Enabled = true
	if got := s.Capabilities(); !slices.Equal(got, []string{"p2p.phone"}) {
		t.Errorf("link on: %v", got)
	}
	s.Phone.Agents, s.Phone.Terminals = true, true
	if got := s.Capabilities(); !slices.Equal(got, []string{"p2p.phone", "p2p.phone.agents", "p2p.phone.terminals"}) {
		t.Errorf("all on: %v", got)
	}
}

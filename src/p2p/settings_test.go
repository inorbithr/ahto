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
	if got := s.Capabilities(); !slices.Equal(got, []string{"p2p.phone", "p2p.phone.own_phones", "p2p.phone.views"}) {
		t.Errorf("link on: %v", got)
	}
	s.Phone.Views = new(false)
	if got := s.Capabilities(); !slices.Equal(got, []string{"p2p.phone", "p2p.phone.own_phones"}) {
		t.Errorf("link on, views off: %v", got)
	}
	s.Phone.Views = nil
	s.Phone.Agents, s.Phone.Terminals = true, true
	if got := s.Capabilities(); !slices.Equal(got, []string{"p2p.phone", "p2p.phone.own_phones", "p2p.phone.agents", "p2p.phone.terminals", "p2p.phone.may_type", "p2p.phone.views"}) {
		t.Errorf("all on: %v", got)
	}
}

// Views are on when the setting says nothing, and a saved false stays false.
func TestSettingsViewsDefault(t *testing.T) {
	for _, tc := range []struct {
		set  *bool
		want bool
	}{{nil, true}, {new(true), true}, {new(false), false}} {
		s := Settings{Phone: Phone{Views: tc.set}}
		if s.Phone.ViewsOn() != tc.want {
			t.Errorf("set %v: on %v", tc.set, s.Phone.ViewsOn())
		}
		if s.SetDefaults(); s.Phone.Views == nil || *s.Phone.Views != tc.want {
			t.Errorf("set %v: %v after the defaults", tc.set, s.Phone.Views)
		}
	}
}

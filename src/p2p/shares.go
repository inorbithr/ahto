package p2p

import (
	"sync/atomic"

	"github.com/inorbithr/ahto/src/internal/repoglob"
)

// Access is what a network may do with a repository this node shares (RFC 0034).
type Access uint8

// Access levels, each implying the ones below it.
const (
	AccessNone Access = iota // not shared
	AccessRead               // list and fetch
	AccessRun                // also dispatch agents to it
)

// String is the access as settings spell it: read, run, or none.
func (a Access) String() string {
	switch a {
	case AccessRead:
		return "read"
	case AccessRun:
		return "run"
	}
	return "none"
}

func parseAccess(s string) Access {
	switch s {
	case "read":
		return AccessRead
	case "run":
		return AccessRun
	}
	return AccessNone
}

// Share gives a network access to the repositories one glob matches.
type Share struct {
	// Repo is a glob over repository identity keys (host/path), as in agents.dispatch.repos.
	Repo string `yaml:"repo"`
	// Access is read or run; run implies read.
	Access string `yaml:"access"`
}

type rule struct {
	glob   string
	access Access
}

// Shares is what this node gives each network, compiled from settings and swapped whole on
// reload. Allows is the check each path that lets data out of the node asks. Today two
// do: a run dispatched here by a peer (agent.Server.Dispatch) needs AccessRun, and a
// member's read of a repository (identity.Service.Authorize) needs AccessRead. The paths
// that carry repositories (RFC 0008 chunk 5) will ask it too.
type Shares struct {
	rules atomic.Pointer[map[string][]rule]
}

// NewShares compiles the networks' share lists.
func NewShares(networks []Network) *Shares {
	s := &Shares{}
	s.Set(networks)
	return s
}

// Set replaces every network's share list at once. Settings.Validate has checked them; an
// entry it would refuse is dropped here, so a bad entry never shares.
func (s *Shares) Set(networks []Network) {
	m := make(map[string][]rule, len(networks))
	for _, n := range networks {
		rs := make([]rule, 0, len(n.Share))
		for _, sh := range n.Share {
			if a := parseAccess(sh.Access); a != AccessNone && repoglob.Valid(sh.Repo) {
				rs = append(rs, rule{sh.Repo, a})
			}
		}
		m[n.ID] = rs
	}
	s.rules.Store(&m)
}

// List is network's share list as Allows enforces it: the entries Set kept, in settings
// order, with their access spelled out. Nil for an unknown network or one sharing nothing.
func (s *Shares) List(network string) []Share {
	m := s.rules.Load()
	if m == nil {
		return nil
	}
	rs := (*m)[network]
	if len(rs) == 0 {
		return nil
	}
	out := make([]Share, len(rs))
	for i, r := range rs {
		out[i] = Share{Repo: r.glob, Access: r.access.String()}
	}
	return out
}

// Allows reports whether network may have access a to repo, a repository identity key.
// A nil Shares, an unknown network, an empty repo and AccessNone are refused. It takes no lock and
// allocates nothing.
func (s *Shares) Allows(network, repo string, a Access) bool {
	if s == nil || a == AccessNone || repo == "" {
		return false
	}
	m := s.rules.Load()
	if m == nil {
		return false
	}
	for _, r := range (*m)[network] {
		if r.access >= a && repoglob.Match(r.glob, repo) {
			return true
		}
	}
	return false
}

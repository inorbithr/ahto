package p2p

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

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
//
// It is also the one place that says a repository may never leave this node (RFC 0062): the
// node-local never_share list. Barred answers it for the paths that are not a share (a bundle
// publish, a scoped grant, a remote admin's read), and Allows asks it before any share glob, so
// no glob, however wide, shares a barred repository.
type Shares struct {
	mu  sync.Mutex // orders the writers
	now atomic.Pointer[sharesNow]
}

// sharesNow is both lists as they hold at one moment. They are one value: a check reads the
// lists of one settings file.
type sharesNow struct {
	rules map[string][]rule
	never []string
}

// load is the lists now, never nil.
func (s *Shares) load() *sharesNow {
	if n := s.now.Load(); n != nil {
		return n
	}
	return &noShares
}

var noShares sharesNow

// NewShares compiles the networks' share lists.
func NewShares(networks []Network) *Shares {
	s := &Shares{}
	s.Set(networks)
	return s
}

// Set replaces every network's share list at once. Settings.Validate has checked them; an
// entry it would refuse is dropped here, so a bad entry never shares.
func (s *Shares) Set(networks []Network) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now.Store(&sharesNow{rules: compileRules(networks), never: s.load().never})
}

// Replace is Set and SetNever in one step, for a reload that may change both. A refused never
// list leaves both as they were.
func (s *Shares) Replace(networks []Network, never []string) error {
	if err := errors.Join(badNeverGlobs(never)...); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now.Store(&sharesNow{rules: compileRules(networks), never: slices.Clone(never)})
	return nil
}

func compileRules(networks []Network) map[string][]rule {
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
	return m
}

// SetNever replaces the never_share list: globs over repository identity keys that no share,
// grant, dispatch list or bundle may let out of this node (RFC 0062). It is swapped whole, like
// Set. An entry repoglob does not accept refuses the whole list and leaves the one in force
// untouched, so a bad edit never drops a bar (Settings.Validate refuses it first, at start and
// on every reload).
func (s *Shares) SetNever(globs []string) error {
	if err := errors.Join(badNeverGlobs(globs)...); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now.Store(&sharesNow{rules: s.load().rules, never: slices.Clone(globs)})
	return nil
}

// badNeverGlobs is one error for each never_share entry that is not a repository glob, the one
// check SetNever and CheckNeverShare share.
func badNeverGlobs(globs []string) (errs []error) {
	for i, g := range globs {
		if !repoglob.Valid(g) {
			errs = append(errs, fmt.Errorf("never_share[%d]: %q is not a repository glob such as github.com/acme/*", i, g))
		}
	}
	return errs
}

// Barring reports whether any repository is barred, so a caller can skip work that only
// matters then. False for a nil Shares. It takes no lock and allocates nothing.
func (s *Shares) Barring() bool {
	if s == nil {
		return false
	}
	return len(s.load().never) > 0
}

// Barred reports whether repo, an identity key or a repository id as somebody typed it, is
// on the never_share list. A nil Shares and an empty list bar nothing. It takes no lock and
// allocates nothing.
func (s *Shares) Barred(repo string) bool {
	if s == nil {
		return false
	}
	return neverShared(s.load().never, repo)
}

// neverShared is the one comparison with the never_share list: of repo and each entry as
// written, and both without what names the git directory (repoglob.TrimGit).
func neverShared(never []string, repo string) bool {
	if repo == "" {
		return false
	}
	bare := repoglob.TrimGit(repo)
	for _, g := range never {
		if repoglob.Deny(g, repo) {
			return true
		}
		if t := entryBare(g); (t != g || bare != repo) && bare != "" && repoglob.Deny(t, bare) {
			return true
		}
	}
	return false
}

// entryBare is repoglob.TrimGit of a never_share entry. A ".git" right after a wildcard is
// part of the pattern and stays: without it "*.git" would name every repository.
func entryBare(g string) string {
	s := strings.TrimSuffix(g, "/")
	if stem, ok := strings.CutSuffix(s, ".git"); ok && stem != "" && strings.IndexByte("*?]", stem[len(stem)-1]) >= 0 {
		return g
	}
	return repoglob.TrimGit(g)
}

// Unmatched is the never_share entries that match no repository anyKey knows: anyKey is
// source.Server.AnyRepoKey, asked for every repository whose rows the lake holds.
func (s *Shares) Unmatched(anyKey func(name string, match func(key string) bool) bool) []string {
	var out []string
	for _, g := range s.load().never {
		if !anyKey("", func(key string) bool { return neverShared([]string{g}, key) }) {
			out = append(out, g)
		}
	}
	return out
}

// CheckNeverShare is the startup refusal of RFC 0062: a never_share entry must be a repository
// glob, and a share entry or an agents.dispatch.repos entry that names a barred repository
// outright (no wildcard) is a mistake the node will not start with. A wildcard entry is fine:
// Allows leaves the barred repositories out when it is asked.
func CheckNeverShare(never []string, networks []Network, dispatchRepos []string) error {
	if len(never) == 0 {
		return nil
	}
	errs := badNeverGlobs(never)
	named := func(where, entry string) {
		if !strings.ContainsAny(entry, `*?[\`) && neverShared(never, entry) {
			errs = append(errs, fmt.Errorf("%s: %q is on never_share; take it off one of the two lists", where, entry))
		}
	}
	for _, n := range networks {
		for j, sh := range n.Share {
			named(fmt.Sprintf("p2p.networks[%s].share[%d].repo", n.ID, j), sh.Repo)
		}
	}
	for i, r := range dispatchRepos {
		named(fmt.Sprintf("agents.dispatch.repos[%d]", i), r)
	}
	return errors.Join(errs...)
}

// List is network's share list as Allows enforces it: the entries Set kept, in settings
// order, with their access spelled out. Nil for an unknown network or one sharing nothing.
func (s *Shares) List(network string) []Share {
	rs := s.load().rules[network]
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
// A nil Shares, an unknown network, an empty repo, AccessNone and a repository on the never_share
// list are refused. It takes no lock and
// allocates nothing.
func (s *Shares) Allows(network, repo string, a Access) bool {
	if s == nil || a == AccessNone || repo == "" {
		return false
	}
	now := s.load()
	if neverShared(now.never, repo) {
		return false
	}
	for _, r := range now.rules[network] {
		if r.access >= a && repoglob.Allow(r.glob, repo) {
			return true
		}
	}
	return false
}

// AllowsNode is Allows for a path that hands a repository, or data derived from one, to the
// node id: the log must name id as a live node with the member role (never the client role),
// and the share list must allow a for the network the policy is for. The network comes from
// the policy, so one network's policy cannot be asked for another's share. A node admitted only
// as relay or bootstrap is a live member of the network and gets nothing. Every peer path that
// serves repositories asks this, not Allows alone (atlas/rfc/0008, 2026-12-17). It takes no
// lock and allocates nothing.
func (s *Shares) AllowsNode(p *Policy, id peer.ID, repo string, a Access) bool {
	return p != nil && p.memberNode(id, time.Now()) && s.Allows(p.network, repo, a)
}

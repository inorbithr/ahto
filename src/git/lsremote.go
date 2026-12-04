package git

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
)

// HeadState is what a remote's HEAD is.
type HeadState uint8

const (
	// HeadNormal points at a branch that exists: the default branch.
	HeadNormal HeadState = iota
	// HeadDetached is an object id with no branch.
	HeadDetached
	// HeadEmpty is a remote with no refs at all.
	HeadEmpty
	// HeadDangling is a remote with refs but no HEAD, or a HEAD that points at a
	// branch that does not exist (unborn).
	HeadDangling
)

func (h HeadState) String() string {
	return [...]string{"normal", "detached", "empty", "dangling"}[h]
}

// AdvertisedRef is one ref a remote advertises.
type AdvertisedRef struct {
	Name string `json:"name"`
	OID  OID    `json:"oid"`
	// Peeled is the object an annotated tag points at, from the "^{}" line; empty
	// for anything else.
	Peeled OID `json:"peeled,omitempty"`
}

// Target is the commit a ref stands for: the peeled id of an annotated tag, else its id.
func (r AdvertisedRef) Target() OID {
	if r.Peeled != "" {
		return r.Peeled
	}
	return r.OID
}

// Advertisement is what ls-remote says about a remote.
type Advertisement struct {
	Format Format
	Head   HeadState
	// HeadTarget is the ref HEAD points at ("refs/heads/main"); also set for an
	// unborn HEAD when the server says where it points.
	HeadTarget string
	// HeadOID is the id HEAD resolves to; empty for an empty or dangling remote.
	HeadOID OID
	// Refs are every advertised ref but HEAD, sorted by name.
	Refs []AdvertisedRef
}

// DefaultBranch is the ref HEAD points at, or "" when there is no default branch.
func (a Advertisement) DefaultBranch() string {
	if a.Head == HeadNormal {
		return a.HeadTarget
	}
	return ""
}

// HeadValue is what a snapshot's head_target holds: the branch HEAD points at, or the
// commit of a detached HEAD, or "".
func (a Advertisement) HeadValue() string {
	if a.Head == HeadDetached {
		return string(a.HeadOID)
	}
	return a.DefaultBranch()
}

// Ref returns the advertised ref with that name.
func (a Advertisement) Ref(name string) (AdvertisedRef, bool) {
	i, ok := slices.BinarySearchFunc(a.Refs, name, func(r AdvertisedRef, n string) int { return strings.Compare(r.Name, n) })
	if !ok {
		return AdvertisedRef{}, false
	}
	return a.Refs[i], true
}

// ParseLsRemote reads the output of `git ls-remote --symref`.
func ParseLsRemote(r io.Reader) (Advertisement, error) {
	var a Advertisement
	refs := map[string]*AdvertisedRef{}
	headSeen := false
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		if line == "" {
			continue
		}
		left, name, ok := strings.Cut(line, "\t")
		if !ok {
			return a, fmt.Errorf("git: ls-remote line %d has no tab: %q", n, line)
		}
		if target, ok := strings.CutPrefix(left, "ref: "); ok {
			if name == "HEAD" {
				a.HeadTarget = target
			}
			continue
		}
		oid, f, err := ParseOID(left)
		if err != nil {
			return a, fmt.Errorf("git: ls-remote line %d: %w", n, err)
		}
		if a.Format == FormatUnknown {
			a.Format = f
		} else if a.Format != f {
			return a, fmt.Errorf("git: ls-remote line %d: a %s id in a %s listing", n, f, a.Format)
		}
		if name == "HEAD" {
			a.HeadOID, headSeen = oid, true
			continue
		}
		if base, ok := strings.CutSuffix(name, "^{}"); ok {
			ref := refs[base]
			if ref == nil {
				return a, fmt.Errorf("git: ls-remote line %d: peeled id of %q before the ref", n, base)
			}
			ref.Peeled = oid
			continue
		}
		refs[name] = &AdvertisedRef{Name: name, OID: oid}
	}
	if err := sc.Err(); err != nil {
		return a, fmt.Errorf("git: reading ls-remote: %w", err)
	}
	for _, ref := range refs {
		a.Refs = append(a.Refs, *ref)
	}
	slices.SortFunc(a.Refs, func(x, y AdvertisedRef) int { return strings.Compare(x.Name, y.Name) })

	switch {
	case headSeen && a.HeadTarget != "":
		a.Head = HeadNormal
	case headSeen:
		a.Head = HeadDetached
	case len(a.Refs) == 0:
		a.Head = HeadEmpty
	default:
		a.Head = HeadDangling
	}
	return a, nil
}

// DefaultPatterns are the refs every crawl asks for: HEAD, branches and tags.
var DefaultPatterns = []string{"HEAD", "refs/heads/*", "refs/tags/*"}

// LsRemote lists the remote's HEAD, branches and tags, and the refs matching patterns.
func (r *Runner) LsRemote(ctx context.Context, url string, patterns []string) (Advertisement, error) {
	args := append([]string{"ls-remote", "--symref", "--", url}, DefaultPatterns...)
	for _, p := range patterns {
		if !slices.Contains(args[4:], p) {
			args = append(args, p)
		}
	}
	out, err := r.Run(ctx, "", nil, args...)
	if err != nil {
		return Advertisement{}, err
	}
	return ParseLsRemote(bytes.NewReader(out))
}

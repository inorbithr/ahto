// Package crawl fetches repositories into the lake: discovery, ref selection, fetch,
// object listing and ingest (atlas/rfc/0004).
package crawl

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/internal/repoglob"
)

// Selection is what the crawl flags ask for.
type Selection struct {
	// Branches are globs over branch names (refs/heads/ left out).
	Branches []string
	// Tags are globs over tag names (refs/tags/ left out).
	Tags []string
	// Refs are globs over full ref names, such as refs/notes/*.
	Refs []string
	// Commits are commits that may not be at any ref.
	Commits []git.OID
	// AllBranches selects every branch.
	AllBranches bool
	// Baseline is "default" (also when empty), "none" or a ref name.
	Baseline string
}

// Selected is what a crawl fetches.
type Selected struct {
	// Refs are the selected refs, sorted by name.
	Refs []git.AdvertisedRef
	// Commits are the commits asked for by id, sorted.
	Commits []git.OID
	// Baseline is the ref "current" views use, a commit id for a detached HEAD, or ""
	// for none.
	Baseline string
}

// IsEmpty reports a selection with nothing to fetch.
func (s Selected) IsEmpty() bool { return len(s.Refs) == 0 && len(s.Commits) == 0 }

// Patterns are the extra ls-remote patterns a selection needs beyond branches and tags.
func (s Selection) Patterns() []string {
	var p []string
	for _, r := range s.Refs {
		if !strings.HasPrefix(r, "refs/heads/") && !strings.HasPrefix(r, "refs/tags/") {
			p = append(p, r)
		}
	}
	if b := s.Baseline; b != "" && b != "default" && b != "none" && strings.HasPrefix(b, "refs/") {
		p = append(p, b)
	}
	return p
}

func (s Selection) explicit() bool {
	return len(s.Branches)+len(s.Tags)+len(s.Refs)+len(s.Commits) > 0 || s.AllBranches
}

// selectRefs picks the refs and commits to fetch from an advertisement
// (atlas/rfc/0004, Selection). It is a pure function.
func selectRefs(a git.Advertisement, s Selection) (Selected, error) {
	var out Selected
	picked := map[string]git.AdvertisedRef{}
	pick := func(r git.AdvertisedRef) { picked[r.Name] = r }
	var errs []error

	globs := func(flag, prefix string, patterns []string) {
		for _, g := range patterns {
			if err := repoglob.Syntax(g); err != nil {
				errs = append(errs, fmt.Errorf("--%s %q: %w", flag, g, err))
				continue
			}
			full := prefix + g
			matched := false
			for _, r := range a.Refs {
				if repoglob.Match(full, r.Name) && (prefix == "" || strings.HasPrefix(r.Name, prefix)) {
					pick(r)
					matched = true
				}
			}
			if !matched {
				errs = append(errs, fmt.Errorf("--%s %q matches no advertised ref", flag, g))
			}
		}
	}
	globs("branch", "refs/heads/", s.Branches)
	globs("tag", "refs/tags/", s.Tags)
	globs("ref", "", s.Refs)
	if s.AllBranches {
		for _, r := range a.Refs {
			if strings.HasPrefix(r.Name, "refs/heads/") {
				pick(r)
			}
		}
	}
	commits := map[git.OID]bool{}
	for _, c := range s.Commits {
		oid, f, err := git.ParseOID(string(c))
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("--commit: %w", err))
		case a.Format != git.FormatUnknown && f != a.Format:
			errs = append(errs, fmt.Errorf("--commit %s is a %s id; the remote uses %s", c, f, a.Format))
		default:
			commits[oid] = true
		}
	}

	switch b := s.Baseline; b {
	case "", "default":
		switch a.Head {
		case git.HeadNormal:
			if r, ok := a.Ref(a.HeadTarget); ok {
				pick(r)
				out.Baseline = r.Name
			}
		case git.HeadDetached:
			commits[a.HeadOID] = true
			out.Baseline = string(a.HeadOID)
		case git.HeadDangling:
			// An implicit baseline with explicit selections means "none".
			if b == "default" || !s.explicit() {
				errs = append(errs, danglingError(a))
			}
		case git.HeadEmpty:
			if b == "default" && s.explicit() {
				errs = append(errs, errors.New("--baseline default: the remote is empty and has no default branch"))
			}
		}
	case "none":
	default:
		r, ok := a.Ref(b)
		for _, p := range []string{"refs/heads/", "refs/tags/"} {
			if !ok && !strings.HasPrefix(b, "refs/") {
				r, ok = a.Ref(p + b)
			}
		}
		if !ok {
			errs = append(errs, fmt.Errorf("--baseline %q is not an advertised ref", b))
			break
		}
		pick(r)
		out.Baseline = r.Name
	}
	if len(errs) > 0 {
		return Selected{}, errors.Join(errs...)
	}

	for _, r := range picked {
		out.Refs = append(out.Refs, r)
	}
	slices.SortFunc(out.Refs, func(x, y git.AdvertisedRef) int { return strings.Compare(x.Name, y.Name) })
	for c := range commits {
		out.Commits = append(out.Commits, c)
	}
	slices.Sort(out.Commits)
	return out, nil
}

func danglingError(a git.Advertisement) error {
	msg := "the remote has refs but no HEAD, so there is no default branch"
	if a.HeadTarget != "" {
		msg = fmt.Sprintf("the remote HEAD points at %s, which does not exist, so there is no default branch", a.HeadTarget)
	}
	return errors.New(msg + "; pass --branch, --tag, --ref, --commit or --baseline=none")
}

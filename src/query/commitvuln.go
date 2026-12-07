package query

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/inorbithr/ahto/src/deps"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/secscan"
)

// Step C of atlas/rfc/0009: advisories whose affected ranges are commits (OSV GIT ranges),
// matched against the commits a repository's chosen commit reaches.

// The kinds of finding, in Finding.Kind: advisories that affect a dependency or the commit,
// and the code signals of step D (src/secscan).
const (
	KindDependency = "vulnerable_dependency"
	KindCommit     = "vulnerable_commit"
	KindSecret     = secscan.KindSecret
	KindDangerous  = secscan.KindDangerous
	KindSensitive  = secscan.KindSensitive
)

// Kinds lists the kinds of finding.
var Kinds = []string{KindDependency, KindCommit, KindSecret, KindDangerous, KindSensitive}

// CodeKinds are the kinds a code scan (ScanCode) finds.
var CodeKinds = []string{KindSecret, KindDangerous, KindSensitive}

// CheckKinds says which of kinds is not a kind of finding.
func CheckKinds(kinds []string) error {
	for _, k := range kinds {
		if !slices.Contains(Kinds, k) {
			return fmt.Errorf("kind %q is not one of %s", k, strings.Join(Kinds, ", "))
		}
	}
	return nil
}

// CheckEcosystem says whether eco, as the filter of a dependency list, names an ecosystem of
// the manifests ahto reads. It is not case sensitive, and "" keeps every one. Findings are not
// checked: a commit finding takes its ecosystem from the advisory (Linux, Maven) or GIT.
func CheckEcosystem(eco string) error {
	if eco == "" || slices.ContainsFunc(deps.Ecosystems, func(e string) bool { return strings.EqualFold(e, eco) }) {
		return nil
	}
	return fmt.Errorf("ecosystem %q is not one of %s", eco, strings.Join(deps.Ecosystems, ", "))
}

// repoAliases maps the identity keys of mirrors to one key, so a GIT range on one copy of
// a history matches a crawl of another. The kernel's OSV records (CVE ids from the kernel
// CNA) name the stable tree on git.kernel.org; most crawls take torvalds/linux from GitHub,
// whose commits the stable tree holds.
var repoAliases = map[string]string{
	"git.kernel.org/pub/scm/linux/kernel/git/stable/linux":                 "linux",
	"git.kernel.org/pub/scm/linux/kernel/git/stable/linux-stable":          "linux",
	"git.kernel.org/pub/scm/linux/kernel/git/torvalds/linux":               "linux",
	"kernel.googlesource.com/pub/scm/linux/kernel/git/stable/linux":        "linux",
	"kernel.googlesource.com/pub/scm/linux/kernel/git/torvalds/linux":      "linux",
	"github.com/torvalds/linux":                                            "linux",
	"github.com/gregkh/linux":                                              "linux",
	"git.kernel.org/pub/scm/linux/kernel/git/stable/linux-stable-rc":       "linux",
	"git.kernel.org/pub/scm/linux/kernel/git/torvalds/linux-2.6":           "linux",
	"git.kernel.org/pub/scm/linux/kernel/git/stable/linux-2.6-stable":      "linux",
	"kernel.googlesource.com/pub/scm/linux/kernel/git/stable/linux-stable": "linux",
}

// kernelKey is the canonical key of the Linux kernel (repoAliases). Its CNA writes one GIT
// range per record whose fixed events are the stable branches' backports; the mainline fix is
// a different commit the record does not list, or no fix is needed there (checked
// 2026-12-07 on CVE-2026-98941, CVE-2026-98938 and CVE-2026-68086: one range, one stable
// fix, no mainline or unaffected marker). So on a kernel range a fix on a diverged line
// (the lake has it, it is not reached from the commit and it does not descend from it) is
// no sign that the commit lacks a fix. A fix that descends from the commit, a fix the lake
// does not have, and a range with no fix keep the finding open.
const kernelKey = "linux"

// canonicalKey is an identity key (git.NormalizeURL) as GIT ranges are matched: lower case,
// mirrors folded (repoAliases), and the Go project's other repositories on
// go.googlesource.com as their github.com/golang copies.
func canonicalKey(key string) string {
	k := strings.ToLower(key)
	if a, ok := repoAliases[k]; ok {
		return a
	}
	if rest, ok := strings.CutPrefix(k, "go.googlesource.com/"); ok {
		return "github.com/golang/" + rest
	}
	return k
}

// rangeRepoKey is the canonical key of a GIT range's repo URL, empty when it is not a URL
// ahto reads.
func rangeRepoKey(url string) string {
	n, err := git.NormalizeURL(url)
	if err != nil {
		return ""
	}
	return canonicalKey(n.IdentityKey)
}

// repoKeys are the canonical keys of the repository: its identity and every remote it was
// fetched from.
func (r *Repo) repoKeys(ctx context.Context) (map[string]bool, error) {
	keys := map[string]bool{canonicalKey(r.Row.IdentityKey): true}
	err := r.e.Each(ctx, `SELECT DISTINCT url FROM remotes WHERE repo_id = ?`, []any{r.Row.RepoID}, func(row []any) error {
		if k := rangeRepoKey(str(row[0])); k != "" {
			keys[k] = true
		}
		return nil
	})
	return keys, err
}

// gitRange is one GIT range of an affected entry, its events by kind.
type gitRange struct {
	eco, pkg                     string
	kernel                       bool // the range names the Linux kernel's repository
	introduced, fixed, last, lim []string
}

// MatchCommits lists the advisories whose GIT ranges name this repository and hold commit.
// Range semantics follow the OSV schema (https://ossf.github.io/osv-schema/, checked
// 2026-11-25): commit is in a range when it reaches an introduced commit ("0" is the
// start of history), reaches no fixed commit, reaches no last_affected commit other than
// itself, and, when the range has limit events, is reached from one of them. A fixed
// commit the lake does not have is not in this history, so it fixes nothing here. Ranges
// are picked in SQL by their repo URL first, then decided against one reach set of commit.
// An advisory is one finding however many of its ranges hold commit; advisories of one
// flaw fold by alias as dependency findings do.
func (r *Repo) MatchCommits(ctx context.Context, commit git.OID) ([]Finding, error) {
	keys, err := r.repoKeys(ctx)
	if err != nil {
		return nil, err
	}
	var urls []string
	err = r.e.Each(ctx, `SELECT DISTINCT repo FROM advisory_events WHERE range_type = 'GIT' AND repo <> ''`, nil, func(row []any) error {
		if u := str(row[0]); keys[rangeRepoKey(u)] {
			urls = append(urls, u)
		}
		return nil
	})
	if err != nil || len(urls) == 0 {
		return nil, err
	}
	g, s, err := r.reach(ctx, commit)
	if err != nil || s == nil {
		return nil, err
	}
	type rangeKey struct {
		id            string
		affected, idx int64
	}
	ranges := map[rangeKey]*gitRange{}
	var order []rangeKey
	err = r.e.Each(ctx, `SELECT advisory_id, affected_idx, range_idx, ecosystem, package, event, value, repo FROM advisory_events
WHERE range_type = 'GIT' AND repo IN (SELECT unnest(string_split(?, ' ')))
ORDER BY advisory_id, affected_idx, range_idx, idx`, []any{strings.Join(urls, " ")}, func(row []any) error {
		k := rangeKey{row[0].(string), asInt64(row[1]), asInt64(row[2])}
		rg := ranges[k]
		if rg == nil {
			rg = &gitRange{eco: str(row[3]), pkg: str(row[4]), kernel: rangeRepoKey(str(row[7])) == kernelKey}
			ranges[k] = rg
			order = append(order, k)
		}
		v := strings.ToLower(strings.TrimSpace(str(row[6])))
		switch str(row[5]) {
		case "introduced":
			rg.introduced = append(rg.introduced, v)
		case "fixed":
			rg.fixed = append(rg.fixed, v)
		case "last_affected":
			rg.last = append(rg.last, v)
		case "limit":
			rg.lim = append(rg.lim, v)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	reached := func(oid string) bool {
		id, ok := g.ids[oid]
		return ok && s.has(id)
	}
	// within says whether a limit commit reaches commit: its own reach set, rarely needed.
	within := func(limits []string) (bool, error) {
		for _, l := range limits {
			_, ls, err := r.reach(ctx, git.OID(l))
			if err != nil {
				return false, err
			}
			if id, ok := g.ids[string(commit)]; ok && ls != nil && ls.has(id) {
				return true, nil
			}
		}
		return false, nil
	}
	// stableOnly says whether every fix of a kernel range is a commit this lake has, that
	// reaches nothing of commit's history and does not descend from commit: a backport on
	// another line. See kernelKey.
	stableOnly := func(fixed []string) (bool, error) {
		if len(fixed) == 0 {
			return false, nil
		}
		cid, ok := g.ids[string(commit)]
		if !ok {
			return false, nil
		}
		for _, f := range fixed {
			if _, known := g.ids[f]; !known || reached(f) {
				return false, nil
			}
			_, fs, err := r.reach(ctx, git.OID(f))
			if err != nil || fs == nil || fs.has(cid) {
				return false, err // a fix still to come here (it descends from commit)
			}
		}
		return true, nil
	}
	type hit struct {
		eco, pkg, introduced string
		fixed                []string
	}
	hits := map[string]*hit{}
	var ids []string
	for _, k := range order {
		rg := ranges[k]
		intro := ""
		for _, i := range rg.introduced {
			if i != "0" && reached(i) {
				intro = i
				break
			}
			if i == "0" && intro == "" {
				intro = "0"
			}
		}
		if intro == "" || slices.ContainsFunc(rg.fixed, reached) ||
			slices.ContainsFunc(rg.last, func(l string) bool { return l != string(commit) && reached(l) }) {
			continue
		}
		if len(rg.lim) > 0 {
			ok, err := within(rg.lim)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
		}
		if rg.kernel {
			so, err := stableOnly(rg.fixed)
			if err != nil {
				return nil, err
			}
			if so {
				continue
			}
		}
		h := hits[k.id]
		if h == nil {
			h = &hit{eco: rg.eco, pkg: rg.pkg, introduced: intro}
			hits[k.id] = h
			ids = append(ids, k.id)
		} else if h.introduced == "0" && intro != "0" {
			h.introduced = intro
		}
		for _, f := range rg.fixed {
			if !slices.Contains(h.fixed, f) {
				h.fixed = append(h.fixed, f)
			}
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	facts, err := r.e.advisoryFacts(ctx, ids)
	if err != nil {
		return nil, err
	}
	groups := foldAliases(facts)
	byRoot := map[string]*Finding{}
	var out []Finding
	var roots []string
	for _, id := range ids {
		a, ok := facts[id]
		if !ok {
			continue // withdrawn
		}
		h, root := hits[id], groups.root[id]
		f := byRoot[root]
		if f == nil {
			eco := h.eco
			if eco == "" && len(a.Ecosystems) > 0 {
				eco = a.Ecosystems[0]
			}
			if eco == "" {
				eco = "GIT"
			}
			f = &Finding{Kind: KindCommit, Advisory: groups.best[root], Ecosystem: eco, Package: h.pkg,
				Introduced: h.introduced, Rule: "git"}
			f.KEV, f.EPSS, f.Percentile = groups.kev[root], groups.epss[root], groups.pct[root]
			for _, m := range groups.members[root] {
				if m != f.ID {
					f.Also = append(f.Also, m)
				}
			}
			byRoot[root] = f
			roots = append(roots, root)
		} else if f.Introduced == "0" && h.introduced != "0" {
			f.Introduced = h.introduced
		}
		for _, x := range h.fixed {
			if !slices.Contains(f.FixedCommits, x) {
				f.FixedCommits = append(f.FixedCommits, x)
			}
		}
	}
	for _, root := range roots {
		f := byRoot[root]
		// The fixes this repository has (on another branch, or later) first: the way out.
		slices.SortStableFunc(f.FixedCommits, func(a, b string) int {
			_, ina := g.ids[a]
			_, inb := g.ids[b]
			switch {
			case ina == inb:
				return 0
			case ina:
				return -1
			}
			return 1
		})
		out = append(out, *f)
	}
	slices.SortStableFunc(out, CompareRisk)
	return out, nil
}

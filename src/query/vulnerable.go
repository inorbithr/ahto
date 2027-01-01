package query

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/inorbithr/ahto/src/advisory"
	"github.com/inorbithr/ahto/src/deps"
	"github.com/inorbithr/ahto/src/git"
)

// Step B of atlas/rfc/0009: the dependencies a repository's manifests pin at a commit,
// matched against the advisory ranges in the lake.

// MaxManifests is the most manifest and project files Manifests lists at one commit.
const MaxManifests = 5000

// ManifestFile is a file at a commit whose base name deps.NamePattern matches.
type ManifestFile struct {
	Path string
	OID  git.OID
}

// ReadBlob reads a blob of a repository of at most most bytes. A larger one is a *git.TooLargeError and is not read.
type ReadBlob func(oid git.OID, most int64) ([]byte, error)

// MaxFilesBytes is how many bytes the manifests of one commit may have together, and its files of pins and of policy.
// The most seen in 20 large public repositories (2026-12-30) are the 17.9 MB of 454 manifests in vercel/examples.
const MaxFilesBytes = 64 << 20

var errFilesBytes = fmt.Errorf("the files before it have over %d MB together", MaxFilesBytes>>20)

// Together is read for the files of one answer: the one that goes over MaxFilesBytes in all is an error, and so is each
// after it.
func (read ReadBlob) Together() ReadBlob {
	left := int64(MaxFilesBytes)
	return func(oid git.OID, most int64) ([]byte, error) {
		if left <= 0 {
			return nil, errFilesBytes
		}
		b, err := read(oid, most)
		if left -= int64(len(b)); left < 0 {
			return nil, errFilesBytes
		}
		return b, err
	}
}

// Manifests lists the manifests, lockfiles and project files at commit, by path, at most
// MaxManifests of them; the bool says whether there were more.
func (r *Repo) Manifests(ctx context.Context, commit git.OID) ([]ManifestFile, bool, error) {
	return r.filesMatching(ctx, commit, `regexp_extract(path, '[^/]*$')`, deps.NamePattern)
}

// FilesMatching lists the files at commit whose full path matches the regular
// expression pattern (such as deps.PinPattern), by path, at most MaxManifests of them;
// the bool says whether there were more.
func (r *Repo) FilesMatching(ctx context.Context, commit git.OID, pattern string) ([]ManifestFile, bool, error) {
	return r.filesMatching(ctx, commit, `path`, pattern)
}

// filesMatching lists the files at commit whose expr (an SQL expression over path)
// matches pattern, by path, at most MaxManifests of them.
func (r *Repo) filesMatching(ctx context.Context, commit git.OID, expr, pattern string) ([]ManifestFile, bool, error) {
	from, files, err := r.filesOf(ctx, commit)
	if err != nil {
		return nil, false, err
	}
	var out []ManifestFile
	err = r.e.Each(ctx, `SELECT path, oid FROM (SELECT path, kind, oid FROM `+from+`)
WHERE kind IN ('file', 'exec') AND path IS NOT NULL AND regexp_matches(`+expr+`, ?)
ORDER BY path LIMIT ?`, append(files, pattern, MaxManifests+1), func(row []any) error {
		out = append(out, ManifestFile{Path: row[0].(string), OID: git.OID(row[1].(string))})
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	if len(out) > MaxManifests {
		return out[:MaxManifests], true, nil
	}
	return out, false, nil
}

// Finding is one thing wrong at a commit. Kind says which: a vulnerable dependency (a
// package version an advisory affects) or a vulnerable commit (a GIT range of an advisory
// holds the commit), each the advisory that describes the flaw best with the others of the
// same flaw folded in; or a code signal (a secret, a dangerous call, a sensitive file),
// which has no advisory but a rule, a path and a line.
type Finding struct {
	Kind string `json:"kind"`
	Advisory
	// Also are the ids of the other advisories of the same flaw (sharing an id or alias).
	Also []string `json:"also,omitempty"`
	// Records are the records of a dependency finding's flaw that name the package, each
	// with its range and whether it matched this version. The flaw counts when any matched;
	// the page shows which one did and the others' ranges when they disagree.
	Records   []Record `json:"records,omitempty"`
	Ecosystem string   `json:"ecosystem"`
	Package   string   `json:"package"`
	Version   string   `json:"version"`
	// Paths are the manifests that pin this version; Direct is true when one of them
	// names the package itself.
	Paths  []string `json:"paths"`
	Direct bool     `json:"direct"`
	// Development is true when every use of the package is one its own manifest marks as for
	// development only (deps.Dependency.Dev), and the flaw is neither known exploited nor
	// malware (MAL-), which count fully whatever the mark. Such a finding is listed, and counted
	// apart from the others, never in the grade. It is a field, not an Aside: the finding is not
	// set aside.
	Development bool `json:"development,omitempty"`
	// Fixed is the lowest version above Version that the advisories say fixes it.
	Fixed string `json:"fixed_version,omitempty"`
	// Rule is how versions were compared: semver, pep440 or generic.
	Rule string `json:"rule"`
	// Introduced is the commit a GIT range says brought the flaw in ("0" for the start of
	// history); FixedCommits are the commits it says fix it, the ones the lake has first.
	Introduced   string   `json:"introduced_commit,omitempty"`
	FixedCommits []string `json:"fixed_commits,omitempty"`
	// The code signals: where (Path, Line, 1-based), which rule (RuleID, with its CWE and
	// Title), and for a secret a Fingerprint (a hash, never the value).
	Path        string `json:"path,omitempty"`
	Line        int    `json:"line,omitempty"`
	RuleID      string `json:"rule_id,omitempty"`
	CWE         string `json:"cwe,omitempty"`
	Title       string `json:"title,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	// VEX is the record in the repository's security.vex.yaml that says this advisory
	// does not apply or is accepted, with its evidence; nil when none. The finding is
	// listed either way; see Graded.
	VEX *VEXStatus `json:"vex,omitempty"`
	// Aside says why the finding is set aside, not counted as an issue: it is in tests,
	// examples, a code generator's folder or a vendored copy (filerole.NonProduct), or a
	// dangerous call its author suppressed with a reasoned comment (AsideSuppressedInCode) or marked reviewed (AsideReviewed). It is
	// listed on request and never graded. Empty for a finding in the product.
	Aside string `json:"aside,omitempty"`
	// AsideReason is the author's reason of a call set aside as AsideSuppressedInCode or
	// AsideReviewed (secscan.Hit.Reason); empty for every other finding.
	AsideReason string `json:"aside_reason,omitempty"`
}

// InDevelopment says whether f is in the development count: of a development-only package,
// and not set aside for another reason.
func (f *Finding) InDevelopment() bool { return f.Development && f.Aside == "" }

// malware says whether one of the advisories ids, or an alias of one, reports a malicious
// package (the OpenSSF MAL- ids).
func malware(ids []string, facts map[string]Advisory) bool {
	is := func(id string) bool { return strings.HasPrefix(id, "MAL-") }
	return slices.ContainsFunc(ids, func(id string) bool { return is(id) || slices.ContainsFunc(facts[id].Aliases, is) })
}

// Record is one advisory record of a flaw: its id, its affected range for the package as
// "introduced 0, last_affected 0.20.0", and whether the range holds the pinned version.
type Record struct {
	ID      string `json:"id"`
	Range   string `json:"range"`
	Matched bool   `json:"matched"`
}

// advisoryFacts are the advisories of ids, by id, without the withdrawn ones.
func (e *Engine) advisoryFacts(ctx context.Context, ids []string) (map[string]Advisory, error) {
	facts := map[string]Advisory{}
	err := e.Each(ctx, "SELECT "+advisoryCols+" FROM ("+advisoryBase+`)
WHERE withdrawn_ts IS NULL AND advisory_id IN (SELECT unnest(string_split(?, ' ')))`, []any{strings.Join(ids, " ")},
		func(r []any) error {
			a := advisoryRow(r)
			facts[a.ID] = a
			return nil
		})
	return facts, err
}

// Exposure is what the advisories say about the packages a repository uses in one
// ecosystem, at any version: how many flaws (advisories folded by alias, not withdrawn)
// name one of them, per severity, and how many are known exploited.
type Exposure struct {
	Ecosystem  string  `json:"ecosystem"`
	Packages   int64   `json:"packages"`
	Advisories int64   `json:"advisories"`
	KEV        int64   `json:"kev"`
	Severities []Count `json:"severities"`
}

// affectedEntry is one affected package of an advisory as the matcher reads it.
type affectedEntry struct {
	eco, pkg string
	ranges   map[int64]*deps.Range
	versions []string
	info     string // informational kind of this entry; "" for a vulnerability
}

// MatchDependencies matches ds against the advisories in the lake. A package pinned by
// several manifests at one version is one dependency. Findings come riskiest first: known
// exploited, then by severity, then by EPSS.
func (e *Engine) MatchDependencies(ctx context.Context, ds []deps.Dependency) ([]Finding, []Exposure, error) {
	type depKey struct{ eco, name, version string }
	type depVal struct {
		paths  []string
		direct bool
		dev    bool // every use is marked development only
	}
	uses := map[depKey]*depVal{}
	names := map[[2]string]bool{} // ecosystem and normal name
	var keys []string
	for _, d := range ds {
		k := depKey{d.Ecosystem, d.Name, d.Version}
		v, ok := uses[k]
		if !ok {
			v = &depVal{dev: true}
			uses[k] = v
		}
		if !slices.Contains(v.paths, d.Path) {
			v.paths = append(v.paths, d.Path)
		}
		v.direct = v.direct || d.Direct
		v.dev = v.dev && d.Dev
		n := [2]string{d.Ecosystem, deps.NormalName(d.Ecosystem, d.Name)}
		if !names[n] {
			names[n] = true
			keys = append(keys, d.Ecosystem+"\t"+strings.ToLower(n[1]))
		}
	}
	if len(keys) == 0 {
		return nil, nil, nil
	}

	// The range events and explicit versions of every advisory that names one of the
	// packages, compared without case (PyPI and crates.io names as deps.NormalName has them); the exact name is
	// checked below. GIT ranges are commits, step C.
	q := `WITH k AS (SELECT split_part(x, chr(9), 1) AS eco, split_part(x, chr(9), 2) AS pkg
  FROM (SELECT unnest(string_split(?, chr(10))) AS x)),
ev AS (SELECT advisory_id, affected_idx, range_idx, idx, ecosystem, package, range_type, event, value, NULL AS version, informational
  FROM advisory_events WHERE range_type <> 'GIT' AND ecosystem IN (SELECT eco FROM k)
  UNION ALL SELECT advisory_id, affected_idx, NULL, NULL, ecosystem, package, NULL, NULL, NULL, version, informational
  FROM advisory_versions WHERE ecosystem IN (SELECT eco FROM k))
SELECT ev.advisory_id, ev.affected_idx, ev.range_idx, ev.ecosystem, ev.package, ev.range_type, ev.event, ev.value, ev.version, ev.informational
FROM ev JOIN k ON k.eco = ev.ecosystem
  AND k.pkg = CASE ev.ecosystem WHEN 'PyPI' THEN ` + pypiNameSQL("ev.package") + `
    WHEN 'crates.io' THEN ` + crateNameSQL("ev.package") + ` ELSE lower(ev.package) END
ORDER BY ev.advisory_id, ev.affected_idx, ev.range_idx NULLS LAST, ev.idx`
	byAdv := map[string]map[int64]*affectedEntry{}
	err := e.Each(ctx, q, []any{strings.Join(keys, "\n")}, func(r []any) error {
		eco, pkg := str(r[3]), str(r[4])
		if !names[[2]string{eco, deps.NormalName(eco, pkg)}] {
			return nil
		}
		id := r[0].(string)
		m := byAdv[id]
		if m == nil {
			m = map[int64]*affectedEntry{}
			byAdv[id] = m
		}
		ai := asInt64(r[1])
		a := m[ai]
		if a == nil {
			a = &affectedEntry{eco: eco, pkg: pkg, ranges: map[int64]*deps.Range{}, info: str(r[9])}
			m[ai] = a
		}
		if v := str(r[8]); v != "" {
			a.versions = append(a.versions, v)
			return nil
		}
		ri := asInt64(r[2])
		rg := a.ranges[ri]
		if rg == nil {
			rg = &deps.Range{Type: str(r[5])}
			a.ranges[ri] = rg
		}
		rg.Events = append(rg.Events, deps.Event{Kind: str(r[6]), Value: str(r[7])})
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	if len(byAdv) == 0 {
		return nil, exposures(names, nil, nil, aliasGroups{}), nil
	}

	// The facts of those advisories, without the withdrawn ones.
	ids := make([]string, 0, len(byAdv))
	for id := range byAdv {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	facts, err := e.advisoryFacts(ctx, ids)
	if err != nil {
		return nil, nil, err
	}

	// One flaw is often in several feeds (a GO- and a GHSA- advisory of one CVE): fold the
	// advisories that share an id or an alias, and let the best described one speak.
	groups := foldAliases(facts)

	// Per dependency and flaw: affected or not, and the lowest fix any advisory names.
	byName := map[[2]string][]namedEntry{} // ecosystem and normal name, ids in order
	for _, id := range ids {
		if _, ok := facts[id]; !ok {
			continue
		}
		for _, ai := range sortedKeys(byAdv[id]) {
			a := byAdv[id][ai]
			n := [2]string{a.eco, deps.NormalName(a.eco, a.pkg)}
			byName[n] = append(byName[n], namedEntry{id, a})
		}
	}
	var out []Finding
	depKeys := make([]depKey, 0, len(uses))
	for k := range uses {
		depKeys = append(depKeys, k)
	}
	slices.SortFunc(depKeys, func(a, b depKey) int {
		return cmp.Or(strings.Compare(a.eco, b.eco), strings.Compare(a.name, b.name), strings.Compare(a.version, b.version))
	})
	for _, k := range depKeys {
		roots, hits := matchRecords(k.eco, k.version, byName[[2]string{k.eco, deps.NormalName(k.eco, k.name)}], groups)
		u := uses[k]
		for _, root := range roots {
			h := hits[root]
			f := Finding{Kind: KindDependency, Advisory: groups.best[root], Ecosystem: k.eco, Package: k.name, Version: k.version,
				Paths: slices.Sorted(slices.Values(u.paths)), Direct: u.direct, Fixed: h.fixed, Rule: deps.Rule(k.eco)}
			f.KEV, f.EPSS, f.Percentile = groups.kev[root], groups.epss[root], groups.pct[root]
			for _, id := range groups.members[root] {
				if id != f.ID {
					f.Also = append(f.Also, id)
				}
			}
			f.Records = h.records
			f.Development = u.dev && !f.KEV && !malware(groups.members[root], facts)
			// RustSec calls it a notice and nobody else rates it above low (see matchRecords),
			// so it is listed, not graded. A known exploited flaw counts whatever a record says.
			if !h.real && !f.KEV {
				f.Aside = h.info
			}
			out = append(out, f)
		}
	}
	slices.SortStableFunc(out, CompareRisk)
	return out, exposures(names, byAdv, facts, groups), nil
}

// namedEntry is one advisory's affected entry for a package.
type namedEntry struct {
	id string
	a  *affectedEntry
}

// groupHit is what the advisories of one flaw say of one dependency: the lowest fix any
// of them names, the ids that matched, and every record's range.
type groupHit struct {
	fixed   string
	ids     []string
	records []Record
	real    bool   // a matching record counts it as a vulnerability
	info    string // the gravest informational kind of the matching entries, "" when none
}

// matchRecords checks every record (advisory entry) for one dependency version and groups
// the matching ones by flaw (alias group root). A hit on any record of a flaw counts, as the
// OSV schema has it. The records of a hit flaw all carry their ranges, in id order, and the
// ones that did not match say so: two feeds may disagree on a range.
func matchRecords(eco, version string, entries []namedEntry, groups aliasGroups) (roots []string, hits map[string]*groupHit) {
	hits = map[string]*groupHit{}
	all := map[string][]Record{} // by group root
	for _, n := range entries {
		id, a := n.id, n.a
		ranges := make([]deps.Range, 0, len(a.ranges))
		for _, ri := range sortedKeys(a.ranges) {
			ranges = append(ranges, *a.ranges[ri])
		}
		ok, fixed := deps.Affected(eco, version, ranges, a.versions)
		root := groups.root[id]
		all[root] = append(all[root], Record{ID: id, Range: describeRanges(ranges, a.versions), Matched: ok})
		if !ok {
			continue
		}
		h := hits[root]
		if h == nil {
			h = &groupHit{}
			hits[root] = h
			roots = append(roots, root)
		}
		if !slices.Contains(h.ids, id) {
			h.ids = append(h.ids, id)
		}
		// A twin of a RustSec notice (a GHSA record of the same flaw: records fold by alias
		// only) rated low or not at all follows the notice. Rated medium or higher it is
		// somebody's own judgement and counts, as any RustSec record that marks nothing does.
		switch {
		case a.info != "":
			if informationalRank(a.info) > informationalRank(h.info) {
				h.info = a.info
			}
		case strings.HasPrefix(id, "RUSTSEC-") || advisory.GradedRank(groups.severity[id]) > advisory.GradedRank("low"):
			h.real = true
		}
		if fixed != "" && (h.fixed == "" || deps.Compare(eco, fixed, h.fixed) < 0) {
			h.fixed = fixed
		}
	}
	for root, h := range hits {
		h.records = all[root]
		slices.SortFunc(h.records, func(a, b Record) int { return strings.Compare(a.ID, b.ID) })
	}
	return roots, hits
}

// The kinds of informational advisory, as Finding.Aside carries them.
const (
	AsideUnmaintained = "unmaintained"
	AsideUnsound      = "unsound"
	AsideNotice       = "notice"
)

// informationalRank orders the kinds, so a finding folded from two says the graver one.
func informationalRank(kind string) int {
	switch kind {
	case AsideUnsound:
		return 3
	case AsideNotice:
		return 2
	case AsideUnmaintained:
		return 1
	}
	return 0
}

// describeRanges writes the events of ranges as a person reads them: "introduced 0,
// last_affected 0.20.0", ranges and the explicit versions joined by "; ".
func describeRanges(ranges []deps.Range, versions []string) string {
	var parts []string
	for _, r := range ranges {
		evs := make([]string, 0, len(r.Events))
		for _, e := range r.Events {
			evs = append(evs, e.Kind+" "+e.Value)
		}
		parts = append(parts, strings.Join(evs, ", "))
	}
	if len(versions) > 0 {
		parts = append(parts, "versions "+strings.Join(versions, ", "))
	}
	return strings.Join(parts, "; ")
}

// CompareRisk orders findings riskiest first: known exploited, then severity, then EPSS,
// then score, then by package and id.
func CompareRisk(a, b Finding) int {
	ep := func(f Finding) float64 {
		if f.EPSS == nil {
			return -1
		}
		return *f.EPSS
	}
	sc := func(f Finding) float64 {
		if f.Score == nil {
			return -1
		}
		return *f.Score
	}
	kev := func(f Finding) int {
		if f.KEV {
			return 1
		}
		return 0
	}
	return cmp.Or(cmp.Compare(kev(b), kev(a)), cmp.Compare(advisory.SeverityRank(b.Severity), advisory.SeverityRank(a.Severity)),
		cmp.Compare(ep(b), ep(a)), cmp.Compare(sc(b), sc(a)), strings.Compare(a.Ecosystem, b.Ecosystem),
		strings.Compare(a.Package, b.Package), strings.Compare(a.Version, b.Version), strings.Compare(a.ID, b.ID), compareCode(a, b))
}

// aliasGroups are advisories folded by shared ids and aliases: each id's root, and per
// root its members (sorted), the advisory that speaks for them and what any of them says
// of exploitation.
type aliasGroups struct {
	root     map[string]string
	severity map[string]string // by advisory id
	members  map[string][]string
	best     map[string]Advisory
	kev      map[string]bool
	epss     map[string]*float64
	pct      map[string]*float64
}

// foldAliases groups the advisories of facts that share an id or alias (union-find). The
// best described advisory of a group has the highest severity, then a score, then the
// highest score, then KEV, then the lowest id.
func foldAliases(facts map[string]Advisory) aliasGroups {
	parent := map[string]string{}
	var find func(string) string
	find = func(x string) string {
		p, ok := parent[x]
		if !ok || p == x {
			parent[x] = x
			return x
		}
		r := find(p)
		parent[x] = r
		return r
	}
	union := func(a, b string) {
		ra, rb := find(a), find(b)
		if ra != rb {
			parent[max(ra, rb)] = min(ra, rb)
		}
	}
	for id, a := range facts {
		find(id)
		for _, al := range a.Aliases {
			union(id, al)
		}
		if a.CVE != "" {
			union(id, a.CVE)
		}
	}
	g := aliasGroups{root: map[string]string{}, severity: map[string]string{}, members: map[string][]string{}, best: map[string]Advisory{},
		kev: map[string]bool{}, epss: map[string]*float64{}, pct: map[string]*float64{}}
	ids := slices.Sorted(func(yield func(string) bool) {
		for id := range facts {
			if !yield(id) {
				return
			}
		}
	})
	for _, id := range ids {
		a := facts[id]
		r := find(id)
		g.root[id], g.severity[id] = r, a.Severity
		g.members[r] = append(g.members[r], id)
		if b, ok := g.best[r]; !ok || better(a, b) {
			g.best[r] = a
		}
		g.kev[r] = g.kev[r] || a.KEV
		if a.EPSS != nil && (g.epss[r] == nil || *a.EPSS > *g.epss[r]) {
			g.epss[r], g.pct[r] = a.EPSS, a.Percentile
		}
	}
	return g
}

// better says whether a describes a flaw better than b.
func better(a, b Advisory) bool {
	if c := cmp.Compare(advisory.SeverityRank(b.Severity), advisory.SeverityRank(a.Severity)); c != 0 {
		return c < 0
	}
	if (a.Score == nil) != (b.Score == nil) {
		return a.Score != nil
	}
	if a.Score != nil && *a.Score != *b.Score {
		return *a.Score > *b.Score
	}
	if a.KEV != b.KEV {
		return a.KEV
	}
	return a.ID < b.ID
}

// exposures counts, per ecosystem the dependencies use, the flaws that name one of their
// packages at any version, with every severity of advisory.Severities in order.
func exposures(names map[[2]string]bool, byAdv map[string]map[int64]*affectedEntry, facts map[string]Advisory, g aliasGroups) []Exposure {
	pkgs := map[string]int64{}
	for n := range names {
		pkgs[n[0]]++
	}
	flaws := map[string]map[string]bool{} // ecosystem to roots
	for id, m := range byAdv {
		if _, ok := facts[id]; !ok {
			continue
		}
		for _, a := range m {
			if flaws[a.eco] == nil {
				flaws[a.eco] = map[string]bool{}
			}
			flaws[a.eco][g.root[id]] = true
		}
	}
	var out []Exposure
	for _, eco := range slices.Sorted(func(yield func(string) bool) {
		for e := range pkgs {
			if !yield(e) {
				return
			}
		}
	}) {
		x := Exposure{Ecosystem: eco, Packages: pkgs[eco]}
		sev := map[string]int64{}
		for root := range flaws[eco] {
			x.Advisories++
			if g.kev[root] {
				x.KEV++
			}
			sev[g.best[root].Severity]++
		}
		for _, s := range advisory.Severities() {
			x.Severities = append(x.Severities, Count{s, sev[s]})
		}
		out = append(out, x)
	}
	return out
}

func sortedKeys[V any](m map[int64]V) []int64 {
	out := make([]int64, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

package query

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/inorbithr/ahto/src/advisory"
	"github.com/inorbithr/ahto/src/deps"
	"github.com/inorbithr/ahto/src/filerole"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/internal/words"
)

// Analysis is what is known of a repository's packages at one commit: the manifests read,
// the packages they pin and the advisories that affect them, by package version or by the
// commit itself (GIT ranges) (atlas/rfc/0009).
type Analysis struct {
	Commit    git.OID
	Manifests []ManifestStatus
	Truncated bool       // more manifests than MaxManifests; the rest were not read
	Packages  []*Package // by ecosystem, name and version
	Findings  []Finding  // riskiest first
	Exposure  []Exposure // per ecosystem the manifests use
	Code      *CodeScan  // the code scan whose findings are among Findings; nil when none ran
	VEX       VEXReport  // the repository's .ahto/security.vex.yaml, whose records mark findings
}

// ManifestStatus is one manifest or lockfile read: how many packages it gave, or why none.
type ManifestStatus struct {
	Path, Ecosystem string
	Dependencies    int
	Error           string
}

// Package is one package at one version, over every manifest that pins it.
type Package struct {
	Ecosystem, Name, Version string
	Paths                    []string
	Direct                   bool
	Local                    bool // every manifest that pins it replaces it with a folder
	Findings                 int64
	Worst                    string // the worst severity of its findings; empty when none
	KEV                      bool
	// Aside is why its findings are set aside (Finding.Aside); empty when none is, or it has none.
	Aside string
	// Development is true when every use of it is marked as for development only
	// (deps.Dependency.Dev); DevelopmentFindings are those of its Findings with
	// Finding.Development: the rest is what counts for it.
	Development         bool
	DevelopmentFindings int64
}

// maxPackages is how many packages the manifests of one commit may name together: they are held until all are read.
const maxPackages = 1_000_000

// Analyse reads the manifests of the repository at commit with read (a blob by its id),
// parses the packages they pin and matches them, and the commit, against the advisories. A manifest that
// cannot be read or parsed is listed with its error; the others still count. So is one that is too large, which is not
// read at all.
func (r *Repo) Analyse(ctx context.Context, commit git.OID, read ReadBlob) (*Analysis, error) {
	files, truncated, err := r.Manifests(ctx, commit)
	if err != nil {
		return nil, err
	}
	a := &Analysis{Commit: commit, Truncated: truncated}
	manifest := read.Together()
	oids := make(map[string]git.OID, len(files))
	for _, f := range files {
		oids[f.Path] = f.OID
	}
	siblings := map[string][]byte{} // read once, for every lockfile of a directory
	var all []deps.Dependency
	for _, f := range files {
		eco, ok := deps.Kind(f.Path)
		if !ok || deps.Skip(f.Path) {
			continue
		}
		m := ManifestStatus{Path: f.Path, Ecosystem: eco}
		data, err := manifest(f.OID, deps.MaxBytes(f.Path))
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			m.Error = "not read: " + errorText(err)
			a.Manifests = append(a.Manifests, m)
			continue
		}
		dir := path.Dir(f.Path)
		sib := func(name string) []byte {
			p := path.Join(dir, name)
			if b, ok := siblings[p]; ok {
				return b
			}
			oid, ok := oids[p]
			if !ok {
				return nil
			}
			b, err := manifest(oid, deps.MaxBytes(p))
			if err != nil {
				b = nil
				if tooLarge := (*git.TooLargeError)(nil); errors.As(err, &tooLarge) || errors.Is(err, errFilesBytes) {
					b = deps.Unread
					a.Manifests = append(a.Manifests, ManifestStatus{Path: p, Ecosystem: eco, Error: "not read: " + errorText(err)})
				}
			}
			siblings[p] = b
			return b
		}
		ds, err := deps.Parse(f.Path, data, sib)
		if err != nil {
			m.Error = errorText(err)
		}
		if len(all)+len(ds) > maxPackages {
			ds, m.Error = nil, fmt.Sprintf("not counted: with it the manifests name over %d packages", maxPackages)
		}
		m.Dependencies = len(ds)
		a.Manifests = append(a.Manifests, m)
		all = append(all, ds...)
	}

	deps.ShipUsed(all)                             // a package one lock file ships is shipped in every other
	pinned := make([]deps.Dependency, 0, len(all)) // a folder's code has no advisories
	for _, d := range all {
		if !d.Local {
			pinned = append(pinned, d)
		}
	}
	if a.Findings, a.Exposure, err = r.e.MatchDependencies(ctx, pinned); err != nil {
		return nil, err
	}
	for i := range a.Findings {
		// Outside the product says more than what the advisory is, so it wins.
		if r := setAside(a.Findings[i].Paths); r != "" {
			a.Findings[i].Aside, a.Findings[i].AsideReason = r, ""
		}
	}
	commits, err := r.MatchCommits(ctx, commit, read)
	if err != nil {
		return nil, err
	}
	if len(commits) > 0 {
		a.Findings = append(a.Findings, commits...)
		slices.SortStableFunc(a.Findings, CompareRisk)
	}
	a.readVEX(ctx, r, commit, read)
	a.readAccepted(ctx, r, commit, read)
	type key struct{ eco, name, version string }
	rows := map[key]*Package{}
	for _, d := range all {
		k := key{d.Ecosystem, d.Name, d.Version}
		p := rows[k]
		if p == nil {
			p = &Package{Ecosystem: d.Ecosystem, Name: d.Name, Version: d.Version, Local: d.Local, Development: d.Dev}
			rows[k] = p
			a.Packages = append(a.Packages, p)
		}
		if !slices.Contains(p.Paths, d.Path) {
			p.Paths = append(p.Paths, d.Path)
		}
		p.Direct = p.Direct || d.Direct
		p.Local = p.Local && d.Local
		p.Development = p.Development && d.Dev
	}
	graded := map[*Package]bool{}
	devWorst := map[*Package]string{} // used when a package has development findings only
	for _, f := range a.Findings {
		p := rows[key{f.Ecosystem, f.Package, f.Version}]
		if p == nil {
			continue
		}
		p.Findings++
		// A package is set aside only when every finding of it is.
		if f.Aside == "" {
			graded[p] = true
			p.Aside = ""
		} else if !graded[p] {
			p.Aside = f.Aside
		}
		p.KEV = p.KEV || f.KEV
		if f.Development {
			p.DevelopmentFindings++
			devWorst[p] = worse(devWorst[p], f.Severity)
		} else {
			p.Worst = worse(p.Worst, f.Severity)
		}
	}
	for p, w := range devWorst {
		if p.Worst == "" {
			p.Worst = w
		}
	}
	slices.SortFunc(a.Packages, func(x, y *Package) int {
		return cmp.Or(strings.Compare(x.Ecosystem, y.Ecosystem), strings.Compare(x.Name, y.Name),
			deps.Compare(x.Ecosystem, x.Version, y.Version))
	})
	for _, p := range a.Packages {
		slices.Sort(p.Paths)
	}
	return a, nil
}

// worse is the higher of two severities; "" is below every one.
func worse(a, b string) string {
	if a == "" || advisory.SeverityRank(b) > advisory.SeverityRank(a) {
		return b
	}
	return a
}

// Grade is the safety level from the worst finding: F when one is known exploited (CISA
// KEV), then E to B by severity (critical, high, medium, the rest), A when there is none.
// The reason says it in words, and what was graded. A dangerous call is listed but not
// graded: it is a call that is often a flaw, not a flaw found, and most large C projects
// call strcpy somewhere. Neither is a finding the repository's security.vex.yaml marks
// not affected or accepted, with its evidence: it stays listed, and the reason counts it.
// A finding in a development-only package (Finding.Development) is not graded either: the
// reason names how many there are, with their severities.
// When a manifest of the product was not read, the reason says so and A becomes "unknown".
func (a *Analysis) Grade() (grade, reason string) {
	var graded []Finding
	dangerous, notAffected, accepted, lapsed, own := 0, 0, 0, 0, 0
	info := map[string]int{}     // informational findings, by kind
	ownRates := map[string]int{} // what the project's own list accepted, by severity
	dev, devRates := 0, map[string]int{}
	for _, f := range a.Findings {
		switch {
		case f.Aside == AsideAcceptedByProject:
			own++
			ownRates[f.Severity]++
		case informationalRank(f.Aside) > 0:
			info[f.Aside]++
		case f.Aside != "":
			// set aside: listed on request, not counted
		case !IsGradedKind(f.Kind):
			dangerous++
		case f.Development && (f.VEX == nil || f.VEX.Lapsed):
			dev++
			devRates[f.Severity]++
		case f.Graded():
			graded = append(graded, f)
			if f.VEX != nil {
				lapsed++
			}
		case f.VEX.Status == VEXAccepted:
			accepted++
		default:
			notAffected++
		}
	}
	grade, reason = a.grade(graded)
	if len(graded) == 0 && notAffected+accepted+own+dev+len(info) > 0 {
		reason = "no finding counted among " + words.Count(len(a.Packages), "package") // "no known vulnerable version" would be untrue
	}
	if dev > 0 {
		more := " more"
		if len(graded) == 0 {
			more = ""
		}
		reason += "; " + strconv.Itoa(dev) + more + " in development tools (" + perSeverity(devRates) + "), listed, counted apart"
	}
	if dangerous > 0 {
		reason += "; " + words.Count(dangerous, "dangerous call") + " listed, not counted"
	}
	if notAffected > 0 {
		reason += "; " + strconv.Itoa(notAffected) + " not affected (with evidence), listed, not counted"
	}
	if accepted > 0 {
		reason += "; " + strconv.Itoa(accepted) + " accepted (with evidence), listed, not counted"
	}
	if len(info) > 0 {
		total, kinds := 0, []string{}
		for _, k := range []string{AsideUnmaintained, AsideUnsound, AsideNotice} {
			if n := info[k]; n > 0 {
				total += n
				kinds = append(kinds, strconv.Itoa(n)+" "+k)
			}
		}
		reason += "; " + strconv.Itoa(total) + " informational (" + strings.Join(kinds, ", ") + "), listed, not counted"
	}
	if own > 0 {
		// The number is said so that a long list cannot make a repository look clean silently.
		// The severities too, so that an accepted critical flaw is seen without reading the list.
		reason += "; " + strconv.Itoa(own) + " accepted by the project's own list (" + perSeverity(ownRates) + "), listed, not counted"
	}
	if lapsed > 0 {
		reason += "; " + strconv.Itoa(lapsed) + " accepted but a fix is known, counted again"
	}
	if s := a.unread(); s != "" {
		reason += "; " + s
		if grade == "A" {
			grade = "unknown" // what was not read may hold any flaw
		}
	}
	if a.VEX.Error != "" {
		reason += "; " + a.VEX.Source + " refused, none of its records apply: " + strings.ReplaceAll(a.VEX.Error, "\n", "; ")
	}
	return grade, reason
}

// unread says which of the product's manifests were not read, so their packages were not
// checked; "" when all were. One outside the product (a test, an example) does not count.
func (a *Analysis) unread() string {
	n := 0
	for _, m := range a.Manifests {
		if m.Error != "" && filerole.NonProduct(m.Path) == "" {
			n++
		}
	}
	var out []string
	if n > 0 {
		out = append(out, words.Count(n, "manifest")+" could not be read")
	}
	if a.Truncated {
		out = append(out, "only the first "+strconv.Itoa(MaxManifests)+" manifests and project files were read")
	}
	return strings.Join(out, ", ")
}

// errorText is what an answer says of an error in a repository's file, whose own words may be as long as the file.
func errorText(err error) string { return words.Clip(err.Error(), 400) }

// readVEX reads the repository's VEX file at commit and marks the findings it is about. A
// file that cannot be read or is invalid is refused whole, and says so in a.VEX.
func (a *Analysis) readVEX(ctx context.Context, r *Repo, commit git.OID, read ReadBlob) {
	fs, _, err := r.FilesMatching(ctx, commit, VEXPattern)
	if err != nil {
		a.VEX.Source, a.VEX.Error = ".ahto/security.vex.yaml", "not looked up: "+errorText(err)
		return
	}
	if len(fs) == 0 {
		return
	}
	if len(fs) > 1 {
		a.VEX.Source = fs[0].Path
		a.VEX.Error = fmt.Sprintf("%s and %s both exist: keep one, none of their records apply", fs[0].Path, fs[1].Path)
		return
	}
	f := fs[0]
	a.VEX.Source = f.Path
	data, err := read(f.OID, MaxVEXBytes)
	if err != nil {
		a.VEX.Error = "not read: " + errorText(err)
		return
	}
	v, err := ParseVEX(f.Path, data)
	if err != nil {
		a.VEX.Error = words.Clip(err.Error(), 2000) // one line for each fault
		return
	}
	a.VEX.Warnings = v.Apply(a.Findings)
}

// grade is Grade over the graded findings, without the dangerous calls.
func (a *Analysis) grade(graded []Finding) (grade, reason string) {
	if len(graded) == 0 {
		if len(a.Manifests) == 0 {
			return "A", "no manifest or lockfile at this commit, so no package to check"
		}
		return "A", "no known vulnerable version among " + words.Count(len(a.Packages), "package")
	}
	kev, worst, rates := 0, "", map[string]int{}
	for _, f := range graded {
		rates[f.Severity]++
		if f.KEV {
			kev++
		}
		if worst == "" || advisory.SeverityRank(f.Severity) > advisory.SeverityRank(worst) {
			worst = f.Severity
		}
	}
	n := words.Count(len(graded), "finding") + " counted"
	each := n + ": " + perSeverity(rates)
	switch {
	case kev > 0:
		verb := " are"
		if kev == 1 {
			verb = " is"
		}
		return "F", strconv.Itoa(kev) + " of " + n + verb + " known exploited (CISA KEV)"
	case worst == "critical":
		return "E", each
	case worst == "high":
		return "D", each
	case worst == "medium":
		return "C", each
	}
	return "B", each
}

// perSeverity says how many there are of each severity, the highest first: "3 critical, 27 high, 15 not
// rated". Only the worst one beside the total reads as if all of them were that bad.
func perSeverity(n map[string]int) string {
	parts := make([]string, 0, len(n))
	known := advisory.Severities()
	for s, c := range n {
		if slices.Contains(known, s) {
			continue
		}
		if s = strings.ToLower(s); !slices.Contains(known, s) { // none, or a word ahto does not know: the parts still add up
			s = "unknown"
		}
		n[s] += c
	}
	for _, s := range known {
		if n[s] == 0 {
			continue
		}
		name := s
		switch s {
		case "unknown":
			name = "not rated"
		case "none":
			name = "rated none"
		}
		parts = append(parts, strconv.Itoa(n[s])+" "+name)
	}
	return strings.Join(parts, ", ")
}

// FindingFilter keeps the findings a reader asked for. The ecosystem is not in it, and
// Keep does not check Kinds (KeepKind does): the lists count the ecosystems and kinds
// before they narrow to them.
type FindingFilter struct {
	SeverityMin                      string // this severity and above; empty for all
	KEVOnly, FixableOnly, DirectOnly bool
	Query                            string   // words, all of which are in the package, ids or summary
	Kinds                            []string // these kinds of finding only; empty for all
	Aside                            bool     // the findings set aside (in tests, examples) instead of the product's
	AsideReason                      string   // with Aside: only the findings set aside for this reason (Finding.Aside); empty for all
}

// KeepKind says whether f is of a kind ff asks for.
func (ff FindingFilter) KeepKind(f *Finding) bool {
	return len(ff.Kinds) == 0 || slices.Contains(ff.Kinds, f.Kind)
}

// AsideByReason counts the findings set aside, by Finding.aside: the one rule the gateway's
// posture and `ahto security posture` share, so their split cannot differ (#1425).
func AsideByReason(fs []Finding) map[string]int {
	by := map[string]int{}
	for i := range fs {
		if r := fs[i].Aside; r != "" {
			by[r]++
		}
	}
	return by
}

// DevelopmentBySeverity counts the findings of development-only packages that are not set
// aside, by severity: the one rule the gateway's posture and `ahto security posture` share.
func DevelopmentBySeverity(fs []Finding) map[string]int {
	by := map[string]int{}
	for i := range fs {
		if fs[i].InDevelopment() {
			by[fs[i].Severity]++
		}
	}
	return by
}

// Fixable says whether a fix is known: a fixed version, or a fixed commit.
func (f *Finding) Fixable() bool { return f.Fixed != "" || len(f.FixedCommits) > 0 }

// Key is the finding's id as the API and the CLI show it, stable for the same flaw and
// place so a reader can track it across commits: the advisory and package, the advisory
// alone for a commit, the rule, path and line for a secret or a call (a secret's
// fingerprint also follows it when its line moves), the rule and path for a file.
func (f *Finding) Key() string {
	switch f.Kind {
	case KindSecret, KindDangerous:
		return f.Kind + ":" + f.RuleID + ":" + f.Path + ":" + strconv.Itoa(f.Line)
	case KindSensitive:
		return f.Kind + ":" + f.RuleID + ":" + f.Path
	case KindCommit:
		return f.Kind + ":" + f.ID
	}
	return f.Kind + ":" + f.ID + ":" + f.Ecosystem + ":" + f.Package + "@" + f.Version
}

// ShownAside says whether a finding set aside is listed in the default list too, which it
// is only when rated high or critical (ADR 0072): a dangerous call its author suppressed with
// a comment or marked reviewed, and a flaw the project's own ignore list accepts. A repository
// can lower its own count both ways, so these show with their aside kind and reason; they stay
// out of the counts and the grade (Graded). A shown finding of a graded kind must be left out
// of every count by whoever lists it: ListFindings' graded view equals GetPosture's counts.
func (f *Finding) ShownAside() bool {
	if advisory.SeverityRank(f.Severity) < advisory.SeverityRank("high") {
		return false
	}
	if f.Aside == AsideAcceptedByProject {
		return true
	}
	return !IsGradedKind(f.Kind) && (f.Aside == AsideSuppressedInCode || f.Aside == AsideReviewed)
}

// Keep says whether f passes.
func (ff FindingFilter) Keep(f *Finding) bool {
	if (f.Aside != "") != ff.Aside && (ff.Aside || !f.ShownAside()) {
		return false
	}
	if ff.Aside && ff.AsideReason != "" && f.Aside != ff.AsideReason {
		return false
	}
	if ff.SeverityMin != "" && advisory.SeverityRank(f.Severity) < advisory.SeverityRank(ff.SeverityMin) {
		return false
	}
	if (ff.KEVOnly && !f.KEV) || (ff.FixableOnly && !f.Fixable()) || (ff.DirectOnly && f.Kind == KindDependency && !f.Direct) {
		return false
	}
	if words := strings.Fields(ff.Query); len(words) > 0 {
		text := strings.Join(append([]string{f.Package, f.ID, f.CVE, f.Summary, f.RuleID, f.Title, f.Path}, append(f.Aliases, f.Also...)...), " ")
		return HasWords(text, words)
	}
	return true
}

// HasWords says whether every word is in s, ignoring case.
func HasWords(s string, words []string) bool {
	s = strings.ToLower(s)
	for _, w := range words {
		if !strings.Contains(s, strings.ToLower(w)) {
			return false
		}
	}
	return true
}

// setAside is the reason a dependency finding is set aside: every manifest that pins the
// version is outside the product (a test fixture, an example, a generator's module), so the
// advisory is not a fault of what the project ships. "" when any manifest is the product's.
func setAside(manifests []string) string {
	reason := ""
	for _, p := range manifests {
		r := filerole.NonProduct(p)
		if r == "" {
			return ""
		}
		reason = r
	}
	return reason
}

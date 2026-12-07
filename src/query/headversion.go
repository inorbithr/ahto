package query

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/inorbithr/ahto/src/deps"
	"github.com/inorbithr/ahto/src/git"
)

// The version of a commit, and the advisories' version ranges that judge it (atlas/rfc/0009,
// "Version ranges decide when the head's version is known"). One place, one rule for every
// repository: a repository's flaws are listed by commit ranges (GIT), but the same records
// carry release ranges (ECOSYSTEM, SEMVER) that say which releases are affected, and a
// release branch's backport is a fix commit no other branch reaches.

// versionFiles are the files at the top of a tree that declare the project's own version,
// read in this order; the first that names a version wins. eco is the ecosystem the file's
// version is in, "" for none (only SEMVER ranges judge it); name reads the package's own name,
// "" when the file has none. Kept short on purpose, and only the root: a monorepo's other
// packages are not read.
var versionFiles = []struct {
	file, eco string
	read      func(b []byte) (version, name string)
}{
	{"Makefile", "Linux", func(b []byte) (string, string) { return makefileVersion(b), "" }},
	{"VERSION", "", func(b []byte) (string, string) { return releaseText(strings.TrimSpace(firstLine(b))), "" }},
	{"package.json", deps.NPM, func(b []byte) (string, string) {
		return releaseText(submatch(packageVersion, b)), submatch(packageName, b)
	}},
	{"Cargo.toml", deps.Crates, cargoPackage},
}

var (
	makeVars       = regexp.MustCompile(`(?m)^(VERSION|PATCHLEVEL|SUBLEVEL|EXTRAVERSION)[ \t]*[:?]?=[ \t]*([^\s#]*)`)
	packageVersion = regexp.MustCompile(`"version"\s*:\s*"([^"]+)"`)
	packageName    = regexp.MustCompile(`"name"\s*:\s*"([^"]+)"`)
	cargoKey       = regexp.MustCompile(`(?m)^(version|name)\s*=\s*"([^"]+)"`)
	cargoTable     = regexp.MustCompile(`(?m)^\[[^\]]+\]`)
)

func firstLine(b []byte) string {
	s, _, _ := strings.Cut(string(b[:min(len(b), 256)]), "\n")
	return s
}

func submatch(re *regexp.Regexp, b []byte) string {
	if m := re.FindSubmatch(b[:min(len(b), 16384)]); m != nil {
		return string(m[1])
	}
	return ""
}

// releaseText is s without a leading v when it reads as a version (deps.IsVersion), else "".
func releaseText(s string) string {
	if deps.IsVersion(s) {
		return strings.TrimPrefix(s, "v")
	}
	return ""
}

// cargoPackage reads version and name from the [package] table of a Cargo.toml only.
func cargoPackage(b []byte) (string, string) {
	b = b[:min(len(b), 16384)]
	heads := cargoTable.FindAllIndex(b, -1)
	for i, h := range heads {
		if string(b[h[0]:h[1]]) != "[package]" {
			continue
		}
		end := len(b)
		if i+1 < len(heads) {
			end = heads[i+1][0]
		}
		var ver, name string
		for _, m := range cargoKey.FindAllSubmatch(b[h[1]:end], -1) {
			if string(m[1]) == "version" && ver == "" {
				ver = string(m[2])
			} else if string(m[1]) == "name" && name == "" {
				name = string(m[2])
			}
		}
		return releaseText(ver), name
	}
	return "", ""
}

// makefileVersion is the release a kernel-style Makefile declares: VERSION.PATCHLEVEL.SUBLEVEL
// and EXTRAVERSION, as 7.4.0-rc6.
func makefileVersion(b []byte) string {
	v := map[string]string{}
	for _, m := range makeVars.FindAllSubmatch(b[:min(len(b), 8192)], -1) {
		if _, seen := v[string(m[1])]; !seen {
			v[string(m[1])] = string(m[2])
		}
	}
	if v["VERSION"] == "" || v["PATCHLEVEL"] == "" {
		return ""
	}
	sub := v["SUBLEVEL"]
	if sub == "" {
		sub = "0"
	}
	return releaseText(v["VERSION"] + "." + v["PATCHLEVEL"] + "." + sub + v["EXTRAVERSION"])
}

// headVer is the version of a commit and where it came from: eco and name say which version
// ranges apply to it (see byVersion).
type headVer struct {
	version, eco, name string
	// perPackage says the repository's tags are named per package (api-v1.2.0 next to v3.0.0),
	// so a bare version tag may belong to another package than a range's.
	perPackage bool
	// floor says version is only a lower bound: the highest release tag reached, or the tag
	// left when a declared file was not trusted. The true version may be higher, so a floor
	// can clear a range only through a fixed event at or below it (see byVersion).
	floor bool
}

// preRelease says v carries a real pre-release marker (7.4.0-rc6, 2.1.0-dev.3, 1.0.0-beta+x):
// a version that sorts below a release not yet made. A hyphen alone is not one: 1.2.3-1, 1.2.3-r1
// and 1.2.3-ubuntu2 are post-release or packaging suffixes. deps.Compare may rank them below
// 1.2.3, but they are not pre-releases of an unreleased 1.2.3, so trusting them less is the safe side.
func preRelease(v string) bool { return preMarker.MatchString(v) }

var preMarker = regexp.MustCompile(`(?i)^v?\d+(\.\d+)*-(alpha|beta|rc|pre|preview|dev|snapshot|canary|nightly)([.0-9+-]|$)`)

// perPackageTag says a tag name carries a version but is not a plain release tag: a package's
// own (api-v1.2.0, pkg@1.2.0, pkg/v1.2.0).
func perPackageTag(name string) bool {
	return releaseText(name) == "" && tagVersion.MatchString(name)
}

var tagVersion = regexp.MustCompile(`\d+\.\d+`)

// samePackage says a range's package name is this repository's: the name the repository is
// shown by, or its last path element.
func (r *Repo) samePackage(pkg string) bool {
	pkg = strings.ToLower(strings.TrimSpace(pkg))
	name := strings.ToLower(strings.TrimSuffix(r.Row.DisplayName, ".git"))
	if pkg == "" || name == "" {
		return false
	}
	base := name[strings.LastIndex(name, "/")+1:]
	return pkg == name || pkg == base || strings.HasSuffix(pkg, "/"+base) || strings.HasSuffix(name, "/"+pkg)
}

// headVersion is the version of the repository at commit, and whether it is known. A version a
// top-level file declares counts only when it is a pre-release (7.4.0-rc6, 2.1.0-dev: below the
// release it names, so a fix in that release is still ahead) or when a release tag the commit
// reaches names the same version; a project often bumps the file right after a release, with
// the next release's fixes not yet in. Otherwise the highest release tag the commit reaches
// counts, a floor (a tag is cut before the commits that follow it). A crawl of the default
// branch alone still lists every advertised tag with the commit it peels to, so tags work
// without being selected. Neither: false, and the commit ranges decide alone.
func (r *Repo) headVersion(ctx context.Context, commit git.OID, read func(git.OID) ([]byte, error), g *graph, s *reached) (headVer, bool, error) {
	var tags []string // the release tags the commit reaches
	best, perPackage := "", false
	err := r.e.Each(ctx, `SELECT name, coalesce(peeled_oid, target_oid) FROM refs
WHERE snapshot_id = ? AND name LIKE 'refs/tags/%'`, []any{r.Snapshot}, func(row []any) error {
		tag := strings.TrimPrefix(str(row[0]), "refs/tags/")
		perPackage = perPackage || perPackageTag(tag)
		v := releaseText(tag)
		if id, ok := g.ids[str(row[1])]; v != "" && ok && s.has(id) {
			tags = append(tags, v)
			if best == "" || deps.Compare("", v, best) > 0 {
				best = v
			}
		}
		return nil
	})
	if err != nil {
		return headVer{}, false, err
	}
	if read != nil {
		files, _, err := r.FilesMatching(ctx, commit, `^(Makefile|VERSION|package\.json|Cargo\.toml)$`)
		if err != nil {
			return headVer{}, false, err
		}
		byName := map[string]git.OID{}
		for _, f := range files {
			byName[f.Path] = f.OID
		}
		for _, vf := range versionFiles {
			oid, ok := byName[vf.file]
			if !ok {
				continue
			}
			b, err := read(oid)
			if err != nil { // a lost blob: try the next source
				continue
			}
			v, name := vf.read(b)
			if v == "" {
				continue
			}
			if preRelease(v) || slices.ContainsFunc(tags, func(t string) bool { return deps.Compare("", t, v) == 0 }) {
				return headVer{version: v, eco: vf.eco, name: name}, true, nil
			}
			break // a release the tags do not name: the file may be ahead of the commit
		}
	}
	return headVer{version: best, perPackage: perPackage, floor: true}, best != "", nil
}

// fixedBelow says every interval of rg has ended at or below v: rg's last event is a fixed
// one and v is not below the highest fixed value.
func fixedBelow(eco, v string, rg *deps.Range) bool {
	last, top := "", ""
	for _, e := range rg.Events {
		last = e.Kind
		if e.Kind == "fixed" && (top == "" || deps.Compare(eco, e.Value, top) > 0) {
			top = e.Value
		}
	}
	return last == "fixed" && top != "" && deps.Compare(eco, v, top) >= 0
}

// byVersion applies the version ranges of the advisories ids, which the commit ranges
// matched at commit, when the version of commit is known (headVersion). The ranges that apply
// are the SEMVER ranges and the ECOSYSTEM ranges in the ecosystem the version came from (for
// the package the file names, when it names one): a Makefile is Linux, package.json npm,
// Cargo.toml crates.io, a tag or a VERSION file only SEMVER. An advisory with applicable
// ranges stays only if one holds the version (OSV [introduced, fixed), compared as the
// range's ecosystem does, deps.Compare). An advisory with none, and every advisory when the
// version is unknown, stays as the commit ranges left it. Why: a fix commit on a release branch
// is never reached from the branch being read, so the commit ranges alone call a head
// vulnerable to a flaw its own version says is fixed (the kernel's records, which list stable
// backports, on the demo, 2026-12-07). The version ranges can clear a match but not make one:
// the commit ranges say whether the flaw's introducing commit is in this history.
func (r *Repo) byVersion(ctx context.Context, commit git.OID, read func(git.OID) ([]byte, error), g *graph, s *reached, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return ids, nil
	}
	head, ok, err := r.headVersion(ctx, commit, read, g, s)
	if err != nil || !ok {
		return ids, err
	}
	type rangeKey struct {
		id            string
		affected, idx int64
	}
	byRange := map[rangeKey]*deps.Range{}
	eco := map[rangeKey]string{}
	var order []rangeKey
	err = r.e.Each(ctx, `SELECT advisory_id, affected_idx, range_idx, range_type, ecosystem, package, event, value FROM advisory_events
WHERE range_type IN ('ECOSYSTEM', 'SEMVER') AND advisory_id IN (SELECT unnest(string_split(?, ' ')))
ORDER BY advisory_id, affected_idx, range_idx, idx`, []any{strings.Join(ids, " ")}, func(row []any) error {
		k := rangeKey{row[0].(string), asInt64(row[1]), asInt64(row[2])}
		rg := byRange[k]
		if rg == nil {
			// A SEMVER range is upstream's own; an ECOSYSTEM range is the version's only when it
			// is in the ecosystem the version came from, for the package the file names. A
			// distro's range (Debian, Alpine) says nothing of an upstream version.
			if str(row[3]) == "ECOSYSTEM" && (head.eco == "" || !strings.EqualFold(str(row[4]), head.eco) ||
				head.name != "" && !strings.EqualFold(str(row[5]), head.name)) {
				return nil
			}
			// A SEMVER range holds no package check of its own, so it judges a version only
			// when the version is that package's: a file that names another package, or a bare
			// tag in a repository whose tags are per package, does not meet it.
			if str(row[3]) == "SEMVER" && (head.name != "" && !strings.EqualFold(str(row[5]), head.name) ||
				head.perPackage && !r.samePackage(str(row[5]))) {
				return nil
			}
			rg = &deps.Range{Type: str(row[3])}
			byRange[k], eco[k] = rg, str(row[4])
			order = append(order, k)
		}
		if rg, ok := byRange[k]; ok {
			rg.Events = append(rg.Events, deps.Event{Kind: str(row[6]), Value: strings.TrimSpace(str(row[7]))})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	has, open := map[string]bool{}, map[string]bool{} // has applicable ranges; one holds the version
	for _, k := range order {
		has[k.id] = true
		in, _ := deps.Affected(eco[k], head.version, []deps.Range{*byRange[k]}, nil)
		// A floor is below the true version, so being under "introduced" or between fixes proves
		// nothing: only a fixed event at or below the floor, the last one the range has, clears.
		if in || head.floor && !fixedBelow(eco[k], head.version, byRange[k]) {
			open[k.id] = true
		}
	}
	return slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return has[id] && !open[id] }), nil
}

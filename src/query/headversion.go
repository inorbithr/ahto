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
// read in this order; the first that names a version wins. Kept short on purpose.
var versionFiles = []struct {
	name    string
	version func(b []byte) string
}{
	{"Makefile", makefileVersion},
	{"VERSION", func(b []byte) string { return versionLike(strings.TrimSpace(firstLine(b))) }},
	{"package.json", func(b []byte) string { return submatch(packageVersion, b) }},
	{"Cargo.toml", func(b []byte) string { return submatch(cargoVersion, b) }},
}

var (
	makeVars       = regexp.MustCompile(`(?m)^(VERSION|PATCHLEVEL|SUBLEVEL|EXTRAVERSION)[ \t]*[:?]?=[ \t]*([^\s#]*)`)
	packageVersion = regexp.MustCompile(`"version"\s*:\s*"([^"]+)"`)
	cargoVersion   = regexp.MustCompile(`(?m)^version\s*=\s*"([^"]+)"`)
	// versionTag is a tag or file text that reads as a release: 1.2, v1.2.3, 7.4-rc6, 2.0.0-beta.1.
	versionTag = regexp.MustCompile(`^v?\d+(?:\.\d+){1,3}(?:[-.]?(?:rc|alpha|beta|pre)\.?\d+)?$`)
)

func firstLine(b []byte) string {
	s, _, _ := strings.Cut(string(b[:min(len(b), 256)]), "\n")
	return s
}

func submatch(re *regexp.Regexp, b []byte) string {
	if m := re.FindSubmatch(b[:min(len(b), 16384)]); m != nil {
		return versionLike(string(m[1]))
	}
	return ""
}

// versionLike is s when it reads as a release version, else "".
func versionLike(s string) string {
	if versionTag.MatchString(s) {
		return strings.TrimPrefix(s, "v")
	}
	return ""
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
	return versionLike(v["VERSION"] + "." + v["PATCHLEVEL"] + "." + sub + v["EXTRAVERSION"])
}

// headVersion is the version of the repository at commit, and whether it is known: first the
// version a top-level file declares (versionFiles), which names the commit itself, then the
// highest release tag the commit reaches, which is a floor (a tag is cut before the commits
// that follow it). A crawl of the default branch alone still lists every advertised tag with
// the commit it peels to, so the tags work without having been selected. It is "" and false
// when neither says; the commit ranges then decide alone.
func (r *Repo) headVersion(ctx context.Context, commit git.OID, read func(git.OID) ([]byte, error), g *graph, s *reached) (string, bool, error) {
	if read != nil {
		files, _, err := r.FilesMatching(ctx, commit, `^(Makefile|VERSION|package\.json|Cargo\.toml)$`)
		if err != nil {
			return "", false, err
		}
		byName := map[string]git.OID{}
		for _, f := range files {
			byName[f.Path] = f.OID
		}
		for _, vf := range versionFiles {
			oid, ok := byName[vf.name]
			if !ok {
				continue
			}
			if b, err := read(oid); err == nil { // a lost blob: try the next source
				if v := vf.version(b); v != "" {
					return v, true, nil
				}
			}
		}
	}
	best := ""
	err := r.e.Each(ctx, `SELECT name, coalesce(peeled_oid, target_oid) FROM refs
WHERE snapshot_id = ? AND name LIKE 'refs/tags/%'`, []any{r.Snapshot}, func(row []any) error {
		v := versionLike(strings.TrimPrefix(str(row[0]), "refs/tags/"))
		if id, ok := g.ids[str(row[1])]; v != "" && ok && s.has(id) && (best == "" || deps.Compare("", v, best) > 0) {
			best = v
		}
		return nil
	})
	return best, best != "", err
}

// byVersion applies the version ranges of the advisories ids, which the commit ranges
// matched at commit, when the version of commit is known: an advisory that has version
// ranges (ECOSYSTEM or SEMVER) stays only if one of them holds that version (OSV's
// [introduced, fixed), compared as the range's ecosystem does, deps.Compare). An advisory
// without version ranges, and every advisory when the version is unknown, stays as the commit
// ranges left it. Why: a fix commit on a release branch is never reached from the branch
// being read, so the commit ranges alone call a head vulnerable to a flaw its own version
// says is fixed (the kernel's records, which list stable backports, on the demo,
// 2026-12-07). The version ranges can clear a match but not make one: the commit ranges say
// whether the flaw's introducing commit is in this history.
func (r *Repo) byVersion(ctx context.Context, commit git.OID, read func(git.OID) ([]byte, error), g *graph, s *reached, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return ids, nil
	}
	ver, ok, err := r.headVersion(ctx, commit, read, g, s)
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
	err = r.e.Each(ctx, `SELECT advisory_id, affected_idx, range_idx, ecosystem, event, value FROM advisory_events
WHERE range_type IN ('ECOSYSTEM', 'SEMVER') AND advisory_id IN (SELECT unnest(string_split(?, ' ')))
ORDER BY advisory_id, affected_idx, range_idx, idx`, []any{strings.Join(ids, " ")}, func(row []any) error {
		k := rangeKey{row[0].(string), asInt64(row[1]), asInt64(row[2])}
		rg := byRange[k]
		if rg == nil {
			rg = &deps.Range{Type: "ECOSYSTEM"}
			byRange[k], eco[k] = rg, str(row[3])
			order = append(order, k)
		}
		rg.Events = append(rg.Events, deps.Event{Kind: str(row[4]), Value: strings.TrimSpace(str(row[5]))})
		return nil
	})
	if err != nil {
		return nil, err
	}
	has, open := map[string]bool{}, map[string]bool{} // has version ranges; one holds ver
	for _, k := range order {
		has[k.id] = true
		if in, _ := deps.Affected(eco[k], ver, []deps.Range{*byRange[k]}, nil); in {
			open[k.id] = true
		}
	}
	return slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return has[id] && !open[id] }), nil
}

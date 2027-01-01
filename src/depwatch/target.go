package depwatch

import (
	"cmp"
	"slices"
	"strings"

	"golang.org/x/mod/module"

	"github.com/inorbithr/ahto/src/deps"
	"github.com/inorbithr/ahto/src/internal/words"
	"github.com/inorbithr/ahto/src/query"
)

// TargetOf is a repository's target at a commit: the Go modules and npm packages its
// manifests name directly (from the security analysis, with the fixes of the advisories
// they are exposed to), the actions and mise tools its pin files name (files holds them,
// by path, with the policy files), and its policy. A pin file that cannot be read is
// left out and named in the returned list. Wants whose version is not a release (a
// branch, "latest") are left out: there is nothing to compare them with.
func TargetOf(repo, commit string, a *query.Analysis, files map[string][]byte) (Target, []string, error) {
	pol, err := LoadPolicy(files)
	if err != nil {
		return Target{}, nil, err
	}
	t := Target{Repo: repo, Commit: commit, Policy: pol}
	type id struct{ eco, name, version string }
	fixes := map[id][]Fix{}
	for _, f := range a.Findings {
		if f.Kind == query.KindDependency && f.Fixed != "" {
			k := id{f.Ecosystem, f.Package, f.Version}
			fixes[k] = append(fixes[k], Fix{ID: f.ID, Version: goV(f.Ecosystem, f.Fixed)})
		}
	}
	byID := map[id]*Want{}
	add := func(eco, name, version string, paths ...string) {
		if !deps.IsVersion(version) {
			return
		}
		k := id{eco, name, version}
		w := byID[k]
		if w == nil {
			w = &Want{Ecosystem: eco, Name: name, Current: goV(eco, version)}
			byID[k] = w
		}
		for _, p := range paths {
			if !slices.Contains(w.Paths, p) {
				w.Paths = append(w.Paths, p)
			}
		}
	}
	for _, p := range a.Packages {
		switch {
		case !p.Direct, p.Local: // a folder of the project has no releases to watch
		case p.Ecosystem == deps.NPM:
			add(p.Ecosystem, p.Name, p.Version, p.Paths...)
		case p.Ecosystem == deps.Go && module.CheckPath(p.Name) == nil: // not the toolchain or stdlib
			add(p.Ecosystem, p.Name, p.Version, p.Paths...)
		}
	}
	var skipped []string
	paths := make([]string, 0, len(files))
	for p := range files {
		if deps.IsPin(p) {
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)
	for _, p := range paths {
		ds, err := deps.ParsePins(p, files[p])
		if err != nil {
			skipped = append(skipped, words.Clip(err.Error(), 400))
			continue
		}
		for _, d := range ds {
			add(d.Ecosystem, d.Name, d.Version, d.Path)
		}
	}
	for k, w := range byID {
		w.Fixes = fixes[k]
		slices.SortFunc(w.Fixes, func(a, b Fix) int { return strings.Compare(a.ID, b.ID) })
		slices.Sort(w.Paths)
		t.Wants = append(t.Wants, *w)
	}
	slices.SortFunc(t.Wants, func(a, b Want) int {
		return cmp.Or(cmp.Compare(a.Ecosystem, b.Ecosystem), cmp.Compare(a.Name, b.Name), deps.Compare(a.Ecosystem, a.Current, b.Current))
	})
	return t, skipped, nil
}

// goV is a Go version as the module proxy names it, with its v; the analysis keeps Go
// versions without it.
func goV(eco, v string) string {
	if eco == deps.Go && v != "" && !strings.HasPrefix(v, "v") {
		return "v" + v
	}
	return v
}

package depwatch

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"

	"github.com/inorbithr/ahto/src/deps"
	"github.com/inorbithr/ahto/src/lake"
)

// Update is one update ahto would propose: a dependency from the version a repository
// uses to the newest version its policy lets it take.
type Update struct {
	Ecosystem string `json:"ecosystem"`
	Name      string `json:"name"`
	From      string `json:"from"`
	To        string `json:"to"`
	// Latest is the newest version of the same kind of update, eligible or not.
	Latest string `json:"latest"`
	// Kind is major, minor or patch: patch and minor updates are proposed together, majors
	// apart, as the repository's Dependabot groups are.
	Kind  string   `json:"kind"`
	Paths []string `json:"paths"`
	// Published is when To was published; zero when the registry gives no date and the
	// first sync that saw it stands in (Seen).
	Published time.Time `json:"published_at,omitzero"`
	Seen      time.Time `json:"first_seen_at,omitzero"`
	// Eligible is when To's cooldown ends: Published (else Seen) plus CooldownDays.
	Eligible     time.Time `json:"eligible_at,omitzero"`
	CooldownDays int       `json:"cooldown_days"`
	// Pending is an update no version of which has cleared its cooldown yet; To is the
	// first that will.
	Pending bool `json:"pending"`
	// Security is an update taken early, past the cooldown, because the version in use
	// has the advisories named and To fixes them.
	Security   bool     `json:"security"`
	Advisories []string `json:"advisories,omitempty"`
}

// Result is the plan of one repository.
type Result struct {
	Updates []Update
	// UpToDate counts the dependencies with no newer version the policy takes.
	UpToDate int
	// Unknown are the dependencies no sync has read yet.
	Unknown []Want
}

// Plan plans the updates of t from the versions ix holds, at now. It reads only: the
// newest eligible version per dependency and kind, a security fix ahead of its cooldown,
// else the next version to clear its cooldown, pending.
func Plan(t Target, ix Index, now time.Time) Result {
	var res Result
	for _, w := range t.Wants {
		rows := ix.Versions(w.Ecosystem, w.Name)
		if rows == nil {
			res.Unknown = append(res.Unknown, w)
			continue
		}
		ups := planWant(t.Policy, w, rows, now)
		if len(ups) == 0 {
			res.UpToDate++
		}
		res.Updates = append(res.Updates, ups...)
	}
	slices.SortFunc(res.Updates, func(a, b Update) int {
		return cmp.Or(compareBool(a.Pending, b.Pending), cmp.Compare(a.Ecosystem, b.Ecosystem),
			cmp.Compare(a.Name, b.Name), compareBool(a.Kind == Major, b.Kind == Major))
	})
	return res
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

// candidate is a version a dependency could move to.
type candidate struct {
	row      lake.PackageVersionRow
	to       string // the version as the pin will spell it
	kind     string
	days     int
	eligible time.Time
}

// planWant plans one dependency: at most a patch-or-minor update and a major one.
func planWant(p Policy, w Want, rows []lake.PackageVersionRow, now time.Time) []Update {
	cur := w.Current
	pre := semver.Prerelease(canon(cur)) != "" && (w.Ecosystem != deps.Go || !module.IsPseudoVersion(cur))
	dots := strings.Count(cur, ".")
	// A Go module not already on a +incompatible version is never moved to one. Go refuses
	// +incompatible for a module that has a go.mod, and the proxy cannot say reliably whether a
	// module has one (it serves a made-up go.mod when none exists). A module with no go.mod could
	// legally move from v1 to v2.0.0+incompatible, but that crosses into a major line without a
	// /vN path, so it stays a choice a person makes by hand, never a planned update.
	noIncompat := w.Ecosystem == deps.Go && semver.Build(cur) != "+incompatible"
	var minor, major []candidate
	for _, r := range rows { // oldest first
		v := r.Version
		if r.Yanked || !deps.IsVersion(v) || deps.Compare(w.Ecosystem, v, cur) <= 0 ||
			(!pre && semver.Prerelease(canon(v)) != "") ||
			(noIncompat && semver.Build(v) == "+incompatible") {
			continue
		}
		to := v
		switch w.Ecosystem {
		case deps.Actions:
			if strings.Count(v, ".") != dots { // v4 moves to v5, v4.2.1 to v4.3.0
				continue
			}
		case deps.Mise:
			to = truncate(v, dots) // a pin of 24 moves to 25, not to 25.1.0
			if deps.Compare(w.Ecosystem, to, cur) <= 0 {
				continue
			}
		}
		kind := Kind(cur, to)
		if p.Ignored(w.Ecosystem, w.Name, v, kind) {
			continue
		}
		days := p.Days(w.Ecosystem, w.Name, kind)
		base := fromMicros(r.PublishedTS)
		if base.IsZero() {
			base = time.UnixMicro(r.SeenTS).UTC()
		}
		c := candidate{row: r, to: to, kind: kind, days: days, eligible: base.Add(time.Duration(days) * 24 * time.Hour)}
		if kind == Major {
			major = append(major, c)
		} else {
			minor = append(minor, c)
		}
	}
	fix, ids := fixFloor(w)
	var out []Update
	for _, cs := range [][]candidate{minor, major} {
		if u, ok := choose(w, cs, fix, ids, now); ok {
			out = append(out, u)
			if u.Security {
				fix = "" // one update carries the fix
			}
		}
	}
	return out
}

// fixFloor is the lowest version that fixes every advisory of w, with their IDs; empty
// when w has none.
func fixFloor(w Want) (string, []string) {
	var floor string
	var ids []string
	for _, f := range w.Fixes {
		if f.Version == "" || deps.Compare(w.Ecosystem, f.Version, w.Current) <= 0 {
			continue
		}
		ids = append(ids, f.ID)
		if floor == "" || deps.Compare(w.Ecosystem, f.Version, floor) > 0 {
			floor = f.Version
		}
	}
	slices.Sort(ids)
	return floor, slices.Compact(ids)
}

// choose picks the update among cs (oldest first) of one kind.
func choose(w Want, cs []candidate, fix string, ids []string, now time.Time) (Update, bool) {
	if len(cs) == 0 {
		return Update{}, false
	}
	var pick *candidate
	for i := range cs {
		if !cs[i].eligible.After(now) {
			pick = &cs[i] // the newest eligible, as cs is oldest first
		}
	}
	security := false
	if fix != "" && (pick == nil || deps.Compare(w.Ecosystem, pick.row.Version, fix) < 0) {
		for i := range cs {
			if deps.Compare(w.Ecosystem, cs[i].row.Version, fix) >= 0 {
				pick, security = &cs[i], true // the lowest version that fixes them, now
				break
			}
		}
	}
	pending := pick == nil
	if pending {
		pick = &cs[0]
		for i := range cs {
			if cs[i].eligible.Before(pick.eligible) {
				pick = &cs[i]
			}
		}
	}
	u := Update{
		Ecosystem: w.Ecosystem, Name: w.Name, From: w.Current, To: pick.to, Latest: cs[len(cs)-1].to,
		Kind: pick.kind, Paths: w.Paths, Published: fromMicros(pick.row.PublishedTS),
		Seen: time.UnixMicro(pick.row.SeenTS).UTC(), Eligible: pick.eligible, CooldownDays: pick.days,
		Pending: pending, Security: security,
	}
	if security {
		u.Advisories = ids
	}
	return u, true
}

// truncate keeps the first dots+1 parts of a dotted version.
func truncate(v string, dots int) string {
	parts := strings.SplitN(v, ".", dots+2)
	if len(parts) > dots+1 {
		parts = parts[:dots+1]
	}
	return strings.Join(parts, ".")
}

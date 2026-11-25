// Package advisory syncs public advisory feeds into the lake (atlas/rfc/0009, A. Advisory
// store): OSV per ecosystem, CISA's Known Exploited Vulnerabilities catalog and FIRST's
// EPSS scores. One sync writes every advisory table in one lake run and replaces them
// whole, so a reader sees one sync or the one before it.
package advisory

import (
	"fmt"
	"slices"
	"strings"
)

// Kind is the format of a feed.
type Kind uint8

// Feed kinds.
const (
	OSV  Kind = iota // a zip of OSV JSON records
	KEV              // CISA's KEV catalog, JSON
	EPSS             // FIRST's EPSS scores, gzipped CSV
)

// Feed is one source a sync downloads.
type Feed struct {
	Name    string // osv:<ecosystem>, kev or epss
	URL     string
	Mirror  string // asked when URL fails; the same file published elsewhere by the same owner
	Kind    Kind
	Default bool // synced when no feed is named
}

const osvBase = "https://osv-vulnerabilities.storage.googleapis.com/"

func osv(ecosystem string, def bool) Feed {
	return Feed{Name: "osv:" + ecosystem, URL: osvBase + ecosystem + "/all.zip", Kind: OSV, Default: def}
}

// Feeds lists every feed ahto knows, defaults first. Sizes checked 2026-11-25: Go 13 MB,
// crates.io 4 MB, PyPI 38 MB, Maven 11 MB, npm 222 MB, Linux 60 MB, GIT 224 MB.
var Feeds = []Feed{
	osv("Go", true), osv("crates.io", true), osv("PyPI", true), osv("Maven", true),
	osv("npm", true), osv("Linux", true),
	{Name: "kev", URL: "https://www.cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json",
		Mirror: "https://raw.githubusercontent.com/cisagov/kev-data/develop/known_exploited_vulnerabilities.json", Kind: KEV, Default: true},
	{Name: "epss", URL: "https://epss.empiricalsecurity.com/epss_scores-current.csv.gz", Kind: EPSS, Default: true},
	osv("GIT", false), osv("RubyGems", false), osv("Packagist", false), osv("NuGet", false),
	osv("Hex", false), osv("Pub", false), osv("Debian", false), osv("Alpine", false),
}

// Select returns the feeds named, in the order of Feeds. No name means the defaults and
// "all" means every feed. An OSV feed may be named by its ecosystem alone ("Go").
func Select(names []string) ([]Feed, error) {
	if len(names) == 0 {
		return slices.DeleteFunc(slices.Clone(Feeds), func(f Feed) bool { return !f.Default }), nil
	}
	want := map[string]bool{}
	for _, n := range names {
		if n == "all" {
			return slices.Clone(Feeds), nil
		}
		f, ok := Lookup(n)
		if !ok {
			return nil, fmt.Errorf("advisory: no feed %q (known: %s)", n, strings.Join(Names(), ", "))
		}
		want[f.Name] = true
	}
	return slices.DeleteFunc(slices.Clone(Feeds), func(f Feed) bool { return !want[f.Name] }), nil
}

// Lookup finds a feed by its name or, for OSV, its ecosystem; case does not matter.
func Lookup(name string) (Feed, bool) {
	for _, f := range Feeds {
		if strings.EqualFold(f.Name, name) || strings.EqualFold(f.Name, "osv:"+name) {
			return f, true
		}
	}
	return Feed{}, false
}

// Names lists every feed's name.
func Names() []string {
	out := make([]string, len(Feeds))
	for i, f := range Feeds {
		out[i] = f.Name
	}
	return out
}

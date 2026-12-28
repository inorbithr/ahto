package advisory

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/lake"
)

// osvRecord is the part of an OSV record (ossf.github.io/osv-schema, 1.x) ahto keeps.
type osvRecord struct {
	ID         string          `json:"id"`
	Published  string          `json:"published"`
	Modified   string          `json:"modified"`
	Withdrawn  string          `json:"withdrawn"`
	Aliases    []string        `json:"aliases"`
	Related    []string        `json:"related"`
	Summary    string          `json:"summary"`
	Details    string          `json:"details"`
	Severity   []osvSeverity   `json:"severity"`
	Affected   []osvAffected   `json:"affected"`
	References []osvReference  `json:"references"`
	Specific   json.RawMessage `json:"database_specific"`
}

type osvSeverity struct {
	Type  string `json:"type"`
	Score string `json:"score"`
}

type osvAffected struct {
	Package struct {
		Ecosystem string `json:"ecosystem"`
		Name      string `json:"name"`
		PURL      string `json:"purl"`
	} `json:"package"`
	Severity []osvSeverity `json:"severity"`
	Ranges   []osvRange    `json:"ranges"`
	Versions []string      `json:"versions"`
	Specific struct {
		Informational string `json:"informational"`
	} `json:"database_specific"`
}

type osvRange struct {
	Type   string              `json:"type"`
	Repo   string              `json:"repo"`
	Events []map[string]string `json:"events"`
}

type osvReference struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

// specific is what ahto reads from database_specific: GitHub's severity and CWEs.
type specific struct {
	Severity json.RawMessage `json:"severity"`
	CWEs     []string        `json:"cwe_ids"`
}

// rows is one record as table rows.
type rows struct {
	adv      lake.AdvisoryRow
	events   []lake.AdvisoryEventRow
	versions []lake.AdvisoryVersionRow
	refs     []lake.AdvisoryRefRow
}

// commitRef finds the commit a fix link names: GitHub and GitLab /commit/<id>,
// git.kernel.org /c/<id>, cgit and gitweb ?id=<id> or h=<id>.
var commitRef = regexp.MustCompile(`(?:/commits?/|/c/|[?&;](?:id|h)=)([0-9a-f]{7,40})(?:[^0-9a-f]|$)`)

// toRows turns a record from feed into rows.
func toRows(feed string, r *osvRecord) rows {
	out := rows{adv: lake.AdvisoryRow{
		AdvisoryID: r.ID, Feed: feed, Summary: r.Summary, Details: r.Details,
		Aliases: strings.Join(r.Aliases, " "), Related: strings.Join(r.Related, " "),
		ModifiedTS: micros(r.Modified), PublishedTS: optMicros(r.Published), WithdrawnTS: optMicros(r.Withdrawn),
	}}
	for _, id := range append([]string{r.ID}, r.Aliases...) {
		if strings.HasPrefix(id, "CVE-") {
			out.adv.CVE = &id
			break
		}
	}
	var spec specific
	_ = json.Unmarshal(r.Specific, &spec)
	sevs := r.Severity
	var ecos, pkgs []string
	for ai, a := range r.Affected {
		sevs = append(sevs, a.Severity...)
		eco, pkg := a.Package.Ecosystem, a.Package.Name
		ecos, pkgs = addOnce(ecos, eco), addOnce(pkgs, pkg)
		info := informational(r.ID, a.Specific.Informational)
		for ri, rg := range a.Ranges {
			for ei, ev := range rg.Events {
				for k, v := range ev {
					out.events = append(out.events, lake.AdvisoryEventRow{
						AdvisoryID: r.ID, AffectedIdx: int32(ai), RangeIdx: int32(ri), Idx: int32(ei),
						Ecosystem: eco, Package: pkg, PURL: a.Package.PURL, RangeType: rg.Type, Repo: rg.Repo,
						Event: k, Value: v, Informational: info,
					})
				}
			}
		}
		for _, v := range a.Versions {
			out.versions = append(out.versions, lake.AdvisoryVersionRow{
				AdvisoryID: r.ID, AffectedIdx: int32(ai), Ecosystem: eco, Package: pkg, Version: v,
				Informational: info,
			})
		}
	}
	out.adv.Ecosystems, out.adv.Packages = strings.Join(ecos, " "), strings.Join(pkgs, " ")
	out.adv.CWEs = strings.Join(spec.CWEs, " ")
	score(&out.adv, sevs, spec)
	for _, ref := range r.References {
		row := lake.AdvisoryRefRow{AdvisoryID: r.ID, Type: ref.Type, URL: ref.URL}
		if m := commitRef.FindStringSubmatch(ref.URL); m != nil {
			row.Commit = &m[1]
		}
		out.refs = append(out.refs, row)
	}
	return out
}

// informational is what RustSec says an affected entry is when it is no vulnerability
// (affected[].database_specific.informational). Only RustSec's own records are believed,
// and only the kinds it documents: any other value leaves the entry a vulnerability.
func informational(id, kind string) string {
	if !strings.HasPrefix(id, "RUSTSEC-") {
		return ""
	}
	switch kind {
	case "unmaintained", "unsound", "notice":
		return kind
	}
	return ""
}

// score sets the vector, score and severity: the score from the first CVSS v3 vector, the
// severity from the feed's own rating (GitHub's) or else from that score.
func score(a *lake.AdvisoryRow, sevs []osvSeverity, spec specific) {
	for _, want := range []string{"CVSS_V3", "CVSS_V4", "CVSS_V2"} {
		for _, s := range sevs {
			if s.Type == want && s.Score != "" {
				v := s.Score
				a.Vector = &v
				break
			}
		}
		if a.Vector != nil {
			break
		}
	}
	if a.Vector != nil {
		if sc, ok := cvss3(*a.Vector); ok {
			a.Score = &sc
		}
	}
	a.Severity = "unknown"
	var named string
	if json.Unmarshal(spec.Severity, &named) == nil && named != "" {
		switch s := strings.ToLower(named); s {
		case "moderate":
			a.Severity = "medium"
		default:
			if slices.Contains(severityOrder, s) {
				a.Severity = s
			}
		}
	}
	if a.Severity == "unknown" && a.Score != nil {
		a.Severity = rating(*a.Score)
	}
}

func addOnce(list []string, s string) []string {
	if s == "" {
		return list
	}
	for _, x := range list {
		if x == s {
			return list
		}
	}
	return append(list, s)
}

func micros(s string) int64 {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return 0
	}
	return t.UnixMicro()
}

func optMicros(s string) *int64 {
	if s == "" {
		return nil
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		v := t.UnixMicro()
		return &v
	}
	return nil
}

// readOSV reads every record of the zip at path and hands it to emit. A record that does
// not decode is counted in skipped and left out; an unreadable zip fails the feed.
func readOSV(ctx context.Context, path, feed string, emit func(rows) error) (records, skipped int64, err error) {
	z, err := zip.OpenReader(path)
	if err != nil {
		return 0, 0, fmt.Errorf("%s: %w", feed, err)
	}
	defer func() { _ = z.Close() }()
	for _, f := range z.File {
		if err := ctx.Err(); err != nil {
			return records, skipped, err
		}
		if !strings.HasSuffix(f.Name, ".json") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return records, skipped, fmt.Errorf("%s: %s: %w", feed, f.Name, err)
		}
		var r osvRecord
		err = json.NewDecoder(rc).Decode(&r)
		_ = rc.Close()
		if err != nil || r.ID == "" {
			skipped++
			continue
		}
		if err := emit(toRows(feed, &r)); err != nil {
			return records, skipped, err
		}
		records++
	}
	return records, skipped, nil
}

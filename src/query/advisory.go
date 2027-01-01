package query

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/advisory"
	"github.com/inorbithr/ahto/src/deps"
	"github.com/inorbithr/ahto/src/lake"
)

// The advisory tables (atlas/rfc/0009) join the maintenance maps here. A sync replaces
// them whole, so compaction only meets them when a person asks for it by name; gc keeps
// every row, as none belongs to a repository.
func init() {
	sortKeys[lake.TableAdvisories] = "advisory_id"
	sortKeys[lake.TableAdvisoryEvents] = "advisory_id, affected_idx, range_idx, idx"
	sortKeys[lake.TableAdvisoryVersion] = "advisory_id, affected_idx"
	sortKeys[lake.TableAdvisoryRefs] = "advisory_id"
	sortKeys[lake.TableKEV] = "cve"
	sortKeys[lake.TableEPSS] = "cve"
	sortKeys[lake.TableAdvisorySources] = "name"
}

// AdvisorySearch is a search of the advisories. The zero value lists every advisory
// that is not withdrawn, newest first.
type AdvisorySearch struct {
	// Query holds words that must all appear in the id, aliases, summary or packages,
	// ignoring case. An id or alias equal to the whole query ranks first.
	Query string
	// Ecosystem and Package keep the advisories that name them exactly.
	Ecosystem, Package string
	// SeverityMin keeps this severity and the ones above it; empty keeps all.
	SeverityMin string
	KEVOnly     bool
	// EPSSMin keeps the advisories whose CVE has at least this EPSS score.
	EPSSMin          float64
	IncludeWithdrawn bool
	// Order is relevance (empty), modified, published, score or epss.
	Order         string
	Limit, Offset int
}

// Advisory is one advisory as a search lists it, with the KEV and EPSS of its CVE.
type Advisory struct {
	ID          string   `json:"id"`
	Aliases     []string `json:"aliases,omitempty"`
	CVE         string   `json:"cve,omitempty"`
	Summary     string   `json:"summary"`
	Severity    string   `json:"severity"`
	Score       *float64 `json:"score,omitempty"`
	Vector      string   `json:"vector,omitempty"`
	PublishedTS *int64   `json:"published_ts,omitempty"`
	ModifiedTS  int64    `json:"modified_ts"`
	WithdrawnTS *int64   `json:"withdrawn_ts,omitempty"`
	KEV         bool     `json:"kev"`
	EPSS        *float64 `json:"epss,omitempty"`
	Percentile  *float64 `json:"epss_percentile,omitempty"`
	Ecosystems  []string `json:"ecosystems,omitempty"`
	Packages    []string `json:"packages,omitempty"`
	CWEs        []string `json:"cwes,omitempty"`
	Feed        string   `json:"feed"`
}

// Count is how many results have one value of a field.
type Count struct {
	Value string `json:"value"`
	Count int64  `json:"count"`
}

// AdvisoryPage is one page of a search, with the totals over every page.
type AdvisoryPage struct {
	Advisories []Advisory `json:"advisories"`
	Total      int64      `json:"total"`
	KEV        int64      `json:"kev"`
	// Ecosystems are the results per ecosystem, the most first; Severities per severity,
	// every one of Severities in that order.
	Ecosystems []Count `json:"ecosystems"`
	Severities []Count `json:"severities"`
	// PublishedByMonth and KEVByMonth are the results per month (YYYY-MM) of publication
	// and of their CVE's addition to KEV, over the FacetMonths months up to the current
	// one, oldest first, every month present. EPSSBuckets are the results per EPSS range
	// of their CVE, every one of EPSSBuckets present; CWEs the ten weaknesses named most.
	PublishedByMonth []Count `json:"published_by_month"`
	KEVByMonth       []Count `json:"kev_by_month"`
	EPSSBuckets      []Count `json:"epss_buckets"`
	CWEs             []Count `json:"cwes"`
}

// FacetMonths is how many months the month facets of a search cover.
const FacetMonths = 36

// EPSSBuckets are the EPSS ranges of a search's facet: [0,0.01), [0.01,0.1), [0.1,0.5) and [0.5,1].
var EPSSBuckets = []string{"0-0.01", "0.01-0.1", "0.1-0.5", "0.5-1"}

// advisoryCols are the columns of an Advisory, over the CTE a of searchSQL.
const advisoryCols = `advisory_id, aliases, cve, summary, severity, score, vector, published_ts, modified_ts,
	withdrawn_ts, kev, epss, percentile, ecosystems, packages, cwes, feed`

// advisoryBase is the advisories with the KEV and EPSS of their CVE.
const advisoryBase = `SELECT a.*, k.cve IS NOT NULL AS kev, e.epss, e.percentile
	FROM advisories a
	LEFT JOIN (SELECT DISTINCT cve FROM kev) k ON k.cve = a.cve
	LEFT JOIN epss e ON e.cve = a.cve`

// crateNameSQL and pypiNameSQL are deps.NormalName in SQL, over one name or a list with spaces between.
func crateNameSQL(col string) string { return "replace(lower(" + col + "), '_', '-')" }
func pypiNameSQL(col string) string  { return "regexp_replace(lower(" + col + "), '[-_.]+', '-', 'g')" }

// where is the filter of s as SQL over advisoryBase, and its arguments.
func (s AdvisorySearch) where() (string, []any, error) {
	var conds []string
	var args []any
	if !s.IncludeWithdrawn {
		conds = append(conds, "withdrawn_ts IS NULL")
	}
	for _, w := range strings.Fields(s.Query) {
		conds = append(conds, "(advisory_id ILIKE ? OR aliases ILIKE ? OR summary ILIKE ? OR packages ILIKE ?)")
		p := "%" + likeEscape(w) + "%"
		args = append(args, p, p, p, p)
	}
	if s.Ecosystem != "" {
		conds = append(conds, "list_contains(string_split(ecosystems, ' '), ?)")
		args = append(args, s.Ecosystem)
	}
	if s.Package != "" {
		// As written, or by the rule of the package's ecosystem, as a finding matches (deps.NormalName).
		conds = append(conds, `(list_contains(string_split(packages, ' '), ?)
  OR list_contains(string_split(ecosystems, ' '), 'crates.io') AND list_contains(string_split(`+crateNameSQL("packages")+`, ' '), ?)
  OR list_contains(string_split(ecosystems, ' '), 'PyPI') AND list_contains(string_split(`+pypiNameSQL("packages")+`, ' '), ?))`)
		args = append(args, s.Package, deps.NormalName(deps.Crates, s.Package), deps.NormalName(deps.PyPI, s.Package))
	}
	if s.SeverityMin != "" {
		severities := advisory.Severities()
		i := slices.Index(severities, s.SeverityMin)
		if i < 0 {
			return "", nil, fmt.Errorf("%w: severity %q is not one of %s", ErrInvalid, s.SeverityMin, strings.Join(severities, ", "))
		}
		keep := severities[:i+1] // the list runs highest down, so this and above; none keeps none and above, unknown keeps all
		conds = append(conds, "severity IN ('"+strings.Join(keep, "','")+"')")
	}
	if s.KEVOnly {
		conds = append(conds, "kev")
	}
	if s.EPSSMin > 0 {
		conds = append(conds, "epss >= ?")
		args = append(args, s.EPSSMin)
	}
	if len(conds) == 0 {
		return "", args, nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args, nil
}

// likeEscape escapes the ILIKE wildcards of w; DuckDB's default escape is the backslash.
func likeEscape(w string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(w)
}

// SearchAdvisories answers one page of s, with the totals and facets over every page.
func (e *Engine) SearchAdvisories(ctx context.Context, s AdvisorySearch) (AdvisoryPage, error) {
	where, args, err := s.where()
	if err != nil {
		return AdvisoryPage{}, err
	}
	if s.Limit <= 0 {
		s.Limit = 50
	}
	if s.Offset < 0 {
		return AdvisoryPage{}, fmt.Errorf("%w: offset %d", ErrInvalid, s.Offset)
	}
	var order string
	var orderArgs []any
	switch s.Order {
	case "", "relevance":
		q := strings.TrimSpace(s.Query)
		order = "(advisory_id = ? OR list_contains(string_split(aliases, ' '), ?)) DESC, modified_ts DESC"
		orderArgs = []any{q, q}
	case "modified":
		order = "modified_ts DESC"
	case "published":
		order = "published_ts DESC NULLS LAST"
	case "score":
		order = "score DESC NULLS LAST, modified_ts DESC"
	case "epss":
		order = "epss DESC NULLS LAST, modified_ts DESC"
	default:
		return AdvisoryPage{}, fmt.Errorf("%w: order %q is not relevance, modified, published, score or epss", ErrInvalid, s.Order)
	}
	cte := "WITH a AS MATERIALIZED (SELECT * FROM (" + advisoryBase + ")" + where + ") "

	var page AdvisoryPage
	q := cte + "SELECT " + advisoryCols + " FROM a ORDER BY " + order + ", advisory_id LIMIT ? OFFSET ?"
	err = e.Each(ctx, q, append(append(slices.Clone(args), orderArgs...), s.Limit, s.Offset), func(r []any) error {
		page.Advisories = append(page.Advisories, advisoryRow(r))
		return nil
	})
	if err != nil {
		return AdvisoryPage{}, err
	}
	facets := cte + `SELECT 'total', '', count(*) FROM a
		UNION ALL SELECT 'kev', '', count(*) FROM a WHERE kev
		UNION ALL SELECT 'severity', severity, count(*) FROM a GROUP BY severity
		UNION ALL SELECT 'ecosystem', eco, count(*) FROM (SELECT unnest(string_split(ecosystems, ' ')) AS eco FROM a) WHERE eco <> '' GROUP BY eco
		UNION ALL SELECT 'published', strftime(make_timestamp(published_ts), '%Y-%m') AS m, count(*) FROM a
			WHERE published_ts >= ? GROUP BY m
		UNION ALL SELECT 'kev_added', left(k.date_added, 7) AS m, count(DISTINCT a.advisory_id) FROM a JOIN kev k ON k.cve = a.cve
			WHERE k.date_added >= ? GROUP BY m
		UNION ALL SELECT 'epss', CASE WHEN epss < 0.01 THEN '0-0.01' WHEN epss < 0.1 THEN '0.01-0.1'
			WHEN epss < 0.5 THEN '0.1-0.5' ELSE '0.5-1' END AS b, count(*) FROM a WHERE epss IS NOT NULL GROUP BY b
		UNION ALL (SELECT 'cwe', cwe, count(*) AS n FROM (SELECT unnest(string_split(cwes, ' ')) AS cwe FROM a)
			WHERE cwe <> '' GROUP BY cwe ORDER BY n DESC, cwe LIMIT 10)`
	months := facetMonths(time.Now())
	first, _ := time.Parse("2006-01", months[0])
	sev, pub, added, epss := map[string]int64{}, map[string]int64{}, map[string]int64{}, map[string]int64{}
	err = e.Each(ctx, facets, append(slices.Clone(args), first.UnixMicro(), months[0]), func(r []any) error {
		n := asInt64(r[2])
		switch r[0].(string) {
		case "total":
			page.Total = n
		case "kev":
			page.KEV = n
		case "severity":
			sev[r[1].(string)] = n
		case "ecosystem":
			page.Ecosystems = append(page.Ecosystems, Count{r[1].(string), n})
		case "published":
			pub[r[1].(string)] = n
		case "kev_added":
			added[r[1].(string)] = n
		case "epss":
			epss[r[1].(string)] = n
		case "cwe":
			page.CWEs = append(page.CWEs, Count{r[1].(string), n})
		}
		return nil
	})
	if err != nil {
		return AdvisoryPage{}, err
	}
	for _, s := range advisory.Severities() {
		page.Severities = append(page.Severities, Count{s, sev[s]})
	}
	for _, m := range months {
		page.PublishedByMonth = append(page.PublishedByMonth, Count{m, pub[m]})
		page.KEVByMonth = append(page.KEVByMonth, Count{m, added[m]})
	}
	for _, b := range EPSSBuckets {
		page.EPSSBuckets = append(page.EPSSBuckets, Count{b, epss[b]})
	}
	slices.SortFunc(page.CWEs, func(a, b Count) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), strings.Compare(a.Value, b.Value))
	})
	slices.SortFunc(page.Ecosystems, func(a, b Count) int {
		if a.Count != b.Count {
			return int(b.Count - a.Count)
		}
		return strings.Compare(a.Value, b.Value)
	})
	return page, nil
}

// facetMonths are the FacetMonths months (YYYY-MM) up to the one of now in UTC, oldest first.
func facetMonths(now time.Time) []string {
	now = now.UTC()
	first := time.Date(now.Year(), now.Month()-FacetMonths+1, 1, 0, 0, 0, 0, time.UTC)
	out := make([]string, FacetMonths)
	for i := range out {
		out[i] = first.AddDate(0, i, 0).Format("2006-01")
	}
	return out
}

// advisoryRow reads one row of advisoryCols.
func advisoryRow(r []any) Advisory {
	return Advisory{
		ID: r[0].(string), Aliases: strings.Fields(str(r[1])), CVE: str(r[2]), Summary: str(r[3]), Severity: str(r[4]),
		Score: optFloat(r[5]), Vector: str(r[6]), PublishedTS: integer(r[7]), ModifiedTS: asInt64(r[8]),
		WithdrawnTS: integer(r[9]), KEV: r[10] == true, EPSS: optFloat(r[11]), Percentile: optFloat(r[12]),
		Ecosystems: strings.Fields(str(r[13])), Packages: strings.Fields(str(r[14])), CWEs: strings.Fields(str(r[15])),
		Feed: str(r[16]),
	}
}

// AdvisoryEvent is one event of an affected range; AdvisoryAffected one affected package.
type AdvisoryEvent struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

type AdvisoryRange struct {
	Type   string          `json:"type"`
	Repo   string          `json:"repo,omitempty"`
	Events []AdvisoryEvent `json:"events"`
}

type AdvisoryAffected struct {
	Ecosystem string          `json:"ecosystem,omitempty"`
	Package   string          `json:"package,omitempty"`
	PURL      string          `json:"purl,omitempty"`
	Ranges    []AdvisoryRange `json:"ranges,omitempty"`
	Versions  []string        `json:"versions,omitempty"`
}

// AdvisoryCommit is a commit an advisory names that a lake repository holds. Role is
// fix (a reference) or the range event: introduced, fixed, last_affected or limit.
type AdvisoryCommit struct {
	Repo   string `json:"repo"`
	Commit string `json:"commit"`
	Role   string `json:"role"`
}

// AdvisoryDetail is one advisory whole.
type AdvisoryDetail struct {
	Advisory
	Details    string                `json:"details"`
	Related    []string              `json:"related,omitempty"`
	Affected   []AdvisoryAffected    `json:"affected,omitempty"`
	References []lake.AdvisoryRefRow `json:"references,omitempty"`
	KEVEntry   *lake.KEVRow          `json:"kev_entry,omitempty"`
	Commits    []AdvisoryCommit      `json:"commits,omitempty"`
}

// Advisory returns the advisory with this id, or else the first one (by id) that has it
// as an alias; ErrNotInLake when there is none.
func (e *Engine) Advisory(ctx context.Context, id string) (AdvisoryDetail, error) {
	id = strings.TrimSpace(id)
	q := "SELECT " + advisoryCols + ", details, related FROM (" + advisoryBase + `)
		WHERE advisory_id = ? OR list_contains(string_split(aliases, ' '), ?)
		ORDER BY advisory_id <> ?, advisory_id LIMIT 1`
	res, err := e.SQL(ctx, q, id, id, id)
	if err != nil {
		return AdvisoryDetail{}, err
	}
	if len(res.Rows) == 0 {
		return AdvisoryDetail{}, notFound("advisory %q %s", id, ErrNotInLake)
	}
	r := res.Rows[0]
	d := AdvisoryDetail{Advisory: advisoryRow(r), Details: str(r[17]), Related: strings.Fields(str(r[18]))}
	id = d.ID

	// The affected entries, from the versions and range events, in the feed's order.
	byIdx := map[int64]*AdvisoryAffected{}
	var order []int64
	entry := func(idx int64, eco, pkg string) *AdvisoryAffected {
		a, ok := byIdx[idx]
		if !ok {
			a = &AdvisoryAffected{Ecosystem: eco, Package: pkg}
			byIdx[idx] = a
			order = append(order, idx)
		}
		return a
	}
	var gitEvents []AdvisoryCommit
	err = e.Each(ctx, `SELECT affected_idx, range_idx, ecosystem, package, purl, range_type, repo, event, value
		FROM advisory_events WHERE advisory_id = ? ORDER BY affected_idx, range_idx, idx`, []any{id}, func(r []any) error {
		a := entry(asInt64(r[0]), str(r[2]), str(r[3]))
		a.PURL = str(r[4])
		ri := int(asInt64(r[1]))
		for len(a.Ranges) <= ri {
			a.Ranges = append(a.Ranges, AdvisoryRange{})
		}
		rg := &a.Ranges[ri]
		rg.Type, rg.Repo = str(r[5]), str(r[6])
		rg.Events = append(rg.Events, AdvisoryEvent{Kind: str(r[7]), Value: str(r[8])})
		if rg.Type == "GIT" && str(r[8]) != "0" {
			gitEvents = append(gitEvents, AdvisoryCommit{Commit: str(r[8]), Role: str(r[7])})
		}
		return nil
	})
	if err != nil {
		return AdvisoryDetail{}, err
	}
	err = e.Each(ctx, `SELECT affected_idx, ecosystem, package, version FROM advisory_versions WHERE advisory_id = ?`,
		[]any{id}, func(r []any) error {
			a := entry(asInt64(r[0]), str(r[1]), str(r[2]))
			a.Versions = append(a.Versions, str(r[3]))
			return nil
		})
	if err != nil {
		return AdvisoryDetail{}, err
	}
	slices.Sort(order)
	for _, i := range order {
		d.Affected = append(d.Affected, *byIdx[i])
	}

	err = e.Each(ctx, `SELECT type, url, commit FROM advisory_refs WHERE advisory_id = ?`, []any{id}, func(r []any) error {
		ref := lake.AdvisoryRefRow{AdvisoryID: id, Type: str(r[0]), URL: str(r[1])}
		if c := str(r[2]); c != "" {
			ref.Commit = &c
			gitEvents = append(gitEvents, AdvisoryCommit{Commit: c, Role: "fix"})
		}
		d.References = append(d.References, ref)
		return nil
	})
	if err != nil {
		return AdvisoryDetail{}, err
	}
	if d.KEV {
		res, err := e.SQL(ctx, `SELECT vendor, product, name, description, required_action, date_added, due_date,
			ransomware, cwes, catalog_version FROM kev WHERE cve = ? LIMIT 1`, d.CVE)
		if err != nil {
			return AdvisoryDetail{}, err
		}
		if len(res.Rows) == 1 {
			k := res.Rows[0]
			d.KEVEntry = &lake.KEVRow{CVE: d.CVE, Vendor: str(k[0]), Product: str(k[1]), Name: str(k[2]), Description: str(k[3]),
				RequiredAct: str(k[4]), DateAdded: str(k[5]), DueDate: str(k[6]), Ransomware: str(k[7]), CWEs: str(k[8]),
				CatalogVersion: str(k[9])}
		}
	}
	if d.Commits, err = e.commitsInLake(ctx, gitEvents); err != nil {
		return AdvisoryDetail{}, err
	}
	return d, nil
}

// commitsInLake finds which lake repositories hold the commits named, by full id or by
// a prefix of at least 7 hex digits, one row per repository, commit and role.
func (e *Engine) commitsInLake(ctx context.Context, named []AdvisoryCommit) ([]AdvisoryCommit, error) {
	var conds []string
	var args []any
	for _, c := range named {
		if len(c.Commit) < 7 || len(c.Commit) > 40 || strings.Trim(strings.ToLower(c.Commit), "0123456789abcdef") != "" {
			continue
		}
		conds = append(conds, "starts_with(rc.commit_oid, ?)")
		args = append(args, strings.ToLower(c.Commit))
	}
	if len(conds) == 0 {
		return nil, nil
	}
	q := `SELECT DISTINCT r.display_name, rc.commit_oid, r.identity_key FROM repo_commits rc
		JOIN repositories r ON r.repo_id = rc.repo_id AND r.removed_run IS NULL
		WHERE ` + strings.Join(conds, " OR ") + ` ORDER BY 1, 2`
	var out []AdvisoryCommit
	err := e.Each(ctx, q, args, func(r []any) error {
		full := str(r[1])
		for _, c := range named {
			if c.Commit != "" && strings.HasPrefix(full, strings.ToLower(c.Commit)) {
				out = append(out, AdvisoryCommit{Repo: lake.DisplayName(str(r[0]), str(r[2])), Commit: full, Role: c.Role})
			}
		}
		return nil
	})
	return slices.Compact(out), err
}

// AdvisorySources are the feeds of the last sync, by name; none before the first.
func (e *Engine) AdvisorySources(ctx context.Context) ([]lake.AdvisorySourceRow, error) {
	var out []lake.AdvisorySourceRow
	err := e.Each(ctx, `SELECT name, url, etag, fetched_ts, changed_ts, bytes, records, status, error, duration_us
		FROM advisory_sources ORDER BY name`, nil, func(r []any) error {
		out = append(out, lake.AdvisorySourceRow{Name: str(r[0]), URL: str(r[1]), ETag: str(r[2]), Fetched: asInt64(r[3]),
			Changed: asInt64(r[4]), Bytes: asInt64(r[5]), Records: asInt64(r[6]), Status: str(r[7]), Error: text(r[8]),
			Duration: asInt64(r[9])})
		return nil
	})
	return out, err
}

// asInt64 is an integer cell, 0 when NULL.
func asInt64(v any) int64 {
	if n := integer(v); n != nil {
		return *n
	}
	return 0
}

func optFloat(v any) *float64 {
	f, ok := v.(float64)
	if !ok {
		return nil
	}
	return &f
}

// AdvisoriesLackInformational says whether advisory rows were stored before ahto read
// RustSec's informational marker (only crates.io has it): the column is NULL in them,
// where a sync writes it, empty or not.
func (e *Engine) AdvisoriesLackInformational(ctx context.Context) (bool, error) {
	lack := false
	err := e.Each(ctx, `SELECT 1 FROM advisory_events WHERE ecosystem = 'crates.io' AND informational IS NULL LIMIT 1`, nil, func([]any) error {
		lack = true
		return nil
	})
	return lack, err
}

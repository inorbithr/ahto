package lake

// The advisory tables (atlas/rfc/0009, A. Advisory store). ahto security sync fills them
// from public feeds (OSV, CISA KEV, FIRST EPSS) and replaces all of them in one run, so a
// reader sees one whole sync or the one before it. Nothing here comes from a repository:
// the security service joins them with the lake's commits and manifests.

// Advisory table names.
const (
	TableAdvisories      = "advisories"
	TableAdvisoryEvents  = "advisory_events"
	TableAdvisoryVersion = "advisory_versions"
	TableAdvisoryRefs    = "advisory_refs"
	TableKEV             = "kev"
	TableEPSS            = "epss"
	TableAdvisorySources = "advisory_sources"
)

// AdvisoryTables lists the advisory tables in the order a sync writes them.
var AdvisoryTables = []string{
	TableAdvisories, TableAdvisoryEvents, TableAdvisoryVersion, TableAdvisoryRefs, TableKEV, TableEPSS,
	TableAdvisorySources,
}

// AdvisoryRow is a row of advisories: one OSV record.
type AdvisoryRow struct {
	AdvisoryID  string   `parquet:"advisory_id" doc:"the OSV id, such as GO-2025-4272, RUSTSEC-2024-0001 or CVE-2024-1086"`
	Feed        string   `parquet:"feed,dict" doc:"the feed it came from, such as osv:Go or osv:Linux"`
	PublishedTS *int64   `parquet:"published_ts,optional" doc:"when it was published, microseconds since 1970 UTC"`
	ModifiedTS  int64    `parquet:"modified_ts" doc:"when it last changed, microseconds since 1970 UTC"`
	WithdrawnTS *int64   `parquet:"withdrawn_ts,optional" doc:"when it was withdrawn, else NULL"`
	Aliases     string   `parquet:"aliases" doc:"other ids of the same issue, space separated (CVE, GHSA)"`
	Related     string   `parquet:"related" doc:"ids of related issues, space separated"`
	CVE         *string  `parquet:"cve,optional" doc:"the first CVE id among the id and its aliases, for joins with kev and epss"`
	Summary     string   `parquet:"summary" doc:"one line"`
	Details     string   `parquet:"details" doc:"the long description, Markdown"`
	Severity    string   `parquet:"severity,dict" doc:"critical, high, medium, low, none (a score of 0) or unknown"`
	Score       *float64 `parquet:"score,optional" doc:"the CVSS base score, from its v3 vector or from the feed, else NULL"`
	Vector      *string  `parquet:"vector,optional" doc:"the CVSS vector the feed gives, else NULL"`
	Ecosystems  string   `parquet:"ecosystems" doc:"the ecosystems of the affected packages, space separated"`
	Packages    string   `parquet:"packages" doc:"the affected package names, space separated"`
	CWEs        string   `parquet:"cwes" doc:"CWE ids the feed gives, space separated"`
}

// AdvisoryEventRow is a row of advisory_events: one event of an affected range, in the
// feed's order. A GIT range names commits; SEMVER and ECOSYSTEM ranges name versions.
type AdvisoryEventRow struct {
	AdvisoryID  string `parquet:"advisory_id,dict" doc:"the advisory"`
	AffectedIdx int32  `parquet:"affected_idx" doc:"which affected entry of the advisory, from 0"`
	RangeIdx    int32  `parquet:"range_idx" doc:"which range of that entry, from 0"`
	Idx         int32  `parquet:"idx" doc:"the event's place in the range, from 0"`
	Ecosystem   string `parquet:"ecosystem,dict" doc:"the package's ecosystem, such as Go, crates.io or Linux; empty for a bare GIT range"`
	Package     string `parquet:"package,dict" doc:"the package name; empty for a bare GIT range"`
	PURL        string `parquet:"purl,dict" doc:"the package URL when the feed gives one"`
	RangeType   string `parquet:"range_type,dict" doc:"GIT, SEMVER or ECOSYSTEM"`
	Repo        string `parquet:"repo,dict" doc:"the repository URL of a GIT range"`
	Event       string `parquet:"event,dict" doc:"introduced, fixed, last_affected or limit"`
	Value       string `parquet:"value" doc:"a version, a commit id, or 0 for the beginning of history"`
	// Informational is per affected entry; NULL in rows stored before the column.
	Informational string `parquet:"informational,dict" doc:"unmaintained, unsound or notice when RustSec marks that entry as not a vulnerability, else empty; NULL in rows synced before it was read"`
}

// AdvisoryVersionRow is a row of advisory_versions: one version an affected entry lists
// by name.
type AdvisoryVersionRow struct {
	AdvisoryID  string `parquet:"advisory_id,dict" doc:"the advisory"`
	AffectedIdx int32  `parquet:"affected_idx" doc:"which affected entry of the advisory, from 0"`
	Ecosystem   string `parquet:"ecosystem,dict" doc:"the package's ecosystem"`
	Package     string `parquet:"package,dict" doc:"the package name"`
	Version     string `parquet:"version" doc:"an affected version"`
	// Informational is per affected entry, as in AdvisoryEventRow.
	Informational string `parquet:"informational,dict" doc:"as in advisory_events"`
}

// AdvisoryRefRow is a row of advisory_refs: one reference of an advisory.
type AdvisoryRefRow struct {
	AdvisoryID string  `parquet:"advisory_id,dict" doc:"the advisory"`
	Type       string  `parquet:"type,dict" doc:"ADVISORY, ARTICLE, FIX, PACKAGE, REPORT, WEB and the other OSV types"`
	URL        string  `parquet:"url" doc:"the link"`
	Commit     *string `parquet:"commit,optional" doc:"the commit id a fix link names (/commit/<id>, /c/<id>, ?id=<id>), else NULL"`
}

// KEVRow is a row of kev: one CVE in CISA's Known Exploited Vulnerabilities catalog.
type KEVRow struct {
	CVE            string `parquet:"cve" doc:"the CVE id"`
	Vendor         string `parquet:"vendor,dict" doc:"the vendor or project"`
	Product        string `parquet:"product,dict" doc:"the product"`
	Name           string `parquet:"name" doc:"CISA's name for the vulnerability"`
	Description    string `parquet:"description" doc:"CISA's short description"`
	RequiredAct    string `parquet:"required_action" doc:"what CISA requires agencies to do"`
	DateAdded      string `parquet:"date_added,dict" doc:"when it was added, YYYY-MM-DD"`
	DueDate        string `parquet:"due_date,dict" doc:"when agencies must act, YYYY-MM-DD"`
	Ransomware     string `parquet:"ransomware,dict" doc:"Known when it is used in ransomware campaigns, else Unknown"`
	CWEs           string `parquet:"cwes" doc:"CWE ids, space separated"`
	CatalogVersion string `parquet:"catalog_version,dict" doc:"the catalog's version"`
}

// EPSSRow is a row of epss: FIRST's Exploit Prediction Scoring System score of one CVE.
type EPSSRow struct {
	CVE        string  `parquet:"cve" doc:"the CVE id"`
	EPSS       float64 `parquet:"epss" doc:"the chance it is exploited in the next 30 days, 0 to 1"`
	Percentile float64 `parquet:"percentile" doc:"its rank among all scored CVEs, 0 to 1"`
	ScoreDate  string  `parquet:"score_date,dict" doc:"the day of the score, YYYY-MM-DD"`
	Model      string  `parquet:"model,dict" doc:"the model version"`
}

// AdvisorySourceRow is a row of advisory_sources: one feed of the last sync.
type AdvisorySourceRow struct {
	Name     string  `parquet:"name" doc:"the feed, such as osv:Go, kev or epss"`
	URL      string  `parquet:"url" doc:"where it is downloaded from"`
	ETag     string  `parquet:"etag" doc:"the ETag of the copy read"`
	Fetched  int64   `parquet:"fetched_ts" doc:"when the copy read was last checked, microseconds since 1970 UTC"`
	Changed  int64   `parquet:"changed_ts" doc:"when the copy read was downloaded, microseconds since 1970 UTC"`
	Bytes    int64   `parquet:"bytes" doc:"the downloaded size"`
	Records  int64   `parquet:"records" doc:"rows it gave: advisories, KEV entries or EPSS scores"`
	Status   string  `parquet:"status,dict" doc:"ok, unchanged (the feed answered 304), or failed (the copy before is kept)"`
	Error    *string `parquet:"error,optional" doc:"why it failed, else NULL"`
	Duration int64   `parquet:"duration_us" doc:"time to fetch and read it, microseconds"`
}

// The advisory tables join Tables and Rows here.
func init() {
	Tables = append(Tables, AdvisoryTables...)
	for t, row := range map[string]any{
		TableAdvisories: AdvisoryRow{}, TableAdvisoryEvents: AdvisoryEventRow{},
		TableAdvisoryVersion: AdvisoryVersionRow{}, TableAdvisoryRefs: AdvisoryRefRow{},
		TableKEV: KEVRow{}, TableEPSS: EPSSRow{}, TableAdvisorySources: AdvisorySourceRow{},
	} {
		Rows[t] = row
	}
}

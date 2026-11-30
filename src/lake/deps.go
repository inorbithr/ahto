package lake

// The dependency watch tables (atlas/rfc/0027, chunk 1). ahto deps sync fills them from
// the package registries: package_versions is replaced whole by each sync, so a reader
// sees one whole sync or the one before it; deps_shadow only grows, one row per update
// ahto would have proposed, so the shadow run can be compared with Dependabot's pull
// requests later. Nothing here is written to a repository.

// Dependency watch table names.
const (
	TablePackageVersions = "package_versions"
	TableDepsShadow      = "deps_shadow"
)

// DepsTables lists the dependency watch tables in the order a sync writes them.
var DepsTables = []string{TablePackageVersions, TableDepsShadow}

// PackageVersionRow is a row of package_versions: one released version of a package.
type PackageVersionRow struct {
	Ecosystem   string `parquet:"ecosystem,dict" doc:"the ecosystem: Go, npm, GitHub Actions or mise"`
	Name        string `parquet:"name" doc:"the package, module, action (owner/repo) or mise tool"`
	Version     string `parquet:"version" doc:"the version as the registry names it, such as v1.2.3 or 1.2.3"`
	PublishedTS *int64 `parquet:"published_ts,optional" doc:"when the registry published it, microseconds since 1970 UTC; NULL when the registry gives no date (the cooldown then counts from seen_ts)"`
	Yanked      bool   `parquet:"yanked" doc:"retracted, deprecated or yanked by its publisher: never proposed"`
	Source      string `parquet:"source,dict" doc:"where it was read: proxy.golang.org, registry.npmjs.org, git ls-remote or mise ls-remote"`
	SeenTS      int64  `parquet:"seen_ts" doc:"when ahto first saw it, microseconds since 1970 UTC"`
}

// DepsShadowRow is a row of deps_shadow: an update ahto would have proposed, recorded
// once, when it was first planned.
type DepsShadowRow struct {
	Repo        string `parquet:"repo" doc:"the repository, owner/name"`
	Ecosystem   string `parquet:"ecosystem,dict" doc:"the ecosystem of the package"`
	Name        string `parquet:"name" doc:"the package"`
	From        string `parquet:"from_version" doc:"the version the repository uses"`
	To          string `parquet:"to_version" doc:"the version ahto would propose"`
	PublishedTS *int64 `parquet:"published_ts,optional" doc:"when to_version was published, microseconds since 1970 UTC, else NULL"`
	EligibleTS  int64  `parquet:"eligible_ts" doc:"when to_version clears the cooldown, microseconds since 1970 UTC"`
	SeenTS      int64  `parquet:"seen_ts" doc:"when ahto first planned this update, microseconds since 1970 UTC"`
}

// The dependency watch tables join Tables and Rows here.
func init() {
	Tables = append(Tables, DepsTables...)
	Rows[TablePackageVersions] = PackageVersionRow{}
	Rows[TableDepsShadow] = DepsShadowRow{}
}

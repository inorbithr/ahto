package query

import (
	"context"

	"github.com/inorbithr/ahto/src/lake"
)

// The dependency watch tables (atlas/rfc/0027) join the maintenance maps here. Neither
// belongs to a repository's history, so gc keeps every row.
func init() {
	sortKeys[lake.TablePackageVersions] = "ecosystem, name, version"
	sortKeys[lake.TableDepsShadow] = "repo, ecosystem, name, seen_ts"
	// A shadow row names its repository by display name; drop_names is the names gc leaves
	// no repository under.
	gcKeep[lake.TableDepsShadow] = "t.repo NOT IN (SELECT name FROM drop_names)"
}

// PackageVersions are the versions the last dependency sync read, by ecosystem and name;
// none before the first.
func (e *Engine) PackageVersions(ctx context.Context) ([]lake.PackageVersionRow, error) {
	var out []lake.PackageVersionRow
	err := e.Each(ctx, `SELECT ecosystem, name, version, published_ts, yanked, source, seen_ts
		FROM package_versions ORDER BY ecosystem, name, seen_ts, version`, nil, func(r []any) error {
		y := boolean(r[4])
		out = append(out, lake.PackageVersionRow{Ecosystem: str(r[0]), Name: str(r[1]), Version: str(r[2]),
			PublishedTS: integer(r[3]), Yanked: y != nil && *y, Source: str(r[5]), SeenTS: asInt64(r[6])})
		return nil
	})
	return out, err
}

// DepsShadow is the shadow log: every update ahto would have proposed, oldest first.
func (e *Engine) DepsShadow(ctx context.Context) ([]lake.DepsShadowRow, error) {
	var out []lake.DepsShadowRow
	err := e.Each(ctx, `SELECT repo, ecosystem, name, from_version, to_version, published_ts, eligible_ts, seen_ts
		FROM deps_shadow ORDER BY seen_ts, repo, ecosystem, name`, nil, func(r []any) error {
		out = append(out, lake.DepsShadowRow{Repo: str(r[0]), Ecosystem: str(r[1]), Name: str(r[2]), From: str(r[3]),
			To: str(r[4]), PublishedTS: integer(r[5]), EligibleTS: asInt64(r[6]), SeenTS: asInt64(r[7])})
		return nil
	})
	return out, err
}

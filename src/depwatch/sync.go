package depwatch

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/inorbithr/ahto/src/deps"
	"github.com/inorbithr/ahto/src/internal/atomicfile"
	"github.com/inorbithr/ahto/src/lake"
)

// Options configure a Sync.
type Options struct {
	// Targets are the repositories to read and plan.
	Targets []Target
	// Readers read each ecosystem; nil means the defaults: the Go proxy, the npm registry,
	// git ls-remote and mise ls-remote.
	Readers []Reader
	// Previous is package_versions as the last sync left it; Shadow is deps_shadow.
	Previous []lake.PackageVersionRow
	Shadow   []lake.DepsShadowRow
	// Now is the clock; time.Now when nil.
	Now func() time.Time
	// Client sends the default readers' requests; http.DefaultClient when nil.
	Client *http.Client
}

// Report is what a sync read and planned.
type Report struct {
	Ecosystems []EcoReport
	// Versions counts package_versions' rows after the sync.
	Versions int
	// Proposed counts the updates the sync added to the shadow log.
	Proposed int
	// Seq is the lake manifest the sync published.
	Seq int64
}

// EcoReport is what a sync read of one ecosystem.
type EcoReport struct {
	Ecosystem string
	Source    string
	// Packages counts the packages read; Versions their versions.
	Packages int
	Versions int
	// Unchanged counts the Go modules the module index said did not move.
	Unchanged int
	// Skipped counts the packages not read because the reader cannot run here (no mise).
	Skipped int
	// Failed counts the packages whose read failed; their versions from the last sync stay.
	Failed int
	// Errors are the first few failures.
	Errors []string
}

// maxErrors caps EcoReport.Errors.
const maxErrors = 5

// DefaultReaders are the readers a sync uses when Options names none.
func DefaultReaders(l *lake.Lake, c *http.Client, now func() time.Time) []Reader {
	return []Reader{
		&GoProxy{Client: c},
		&NPM{Client: c, Dir: filepath.Join(l.FeedDir(), "deps", "npm"), Now: now},
		&Actions{},
		&Mise{},
	}
}

// goCursor is where the Go reader's module index cursor is kept.
type goCursor struct {
	Since time.Time `json:"since"`
}

// Sync reads the registries for the direct dependencies of every target, replaces
// package_versions with what it read, plans each target and adds the updates it would
// propose that the shadow log does not hold yet. A package whose read fails keeps its
// versions from the last sync. It writes nothing to a repository. The lake must be open
// for writing.
func Sync(ctx context.Context, l *lake.Lake, o Options) (Report, error) {
	now := time.Now
	if o.Now != nil {
		now = o.Now
	}
	start := now().UTC()
	readers := o.Readers
	if readers == nil {
		readers = DefaultReaders(l, o.Client, now)
	}
	byEco := map[string]Reader{}
	for _, r := range readers {
		byEco[r.Ecosystem()] = r
	}
	prev := NewIndex(o.Previous)

	// The packages to read: every direct dependency of every target, once.
	var wanted []key
	seen := map[key]bool{}
	for _, t := range o.Targets {
		for _, w := range t.Wants {
			k := key{w.Ecosystem, w.Name}
			if !seen[k] && byEco[k.eco] != nil {
				seen[k] = true
				wanted = append(wanted, k)
			}
		}
	}
	slices.SortFunc(wanted, func(a, b key) int { return cmp.Or(cmp.Compare(a.eco, b.eco), cmp.Compare(a.name, b.name)) })

	// The module index says which Go modules moved since the last sync; the others keep
	// their rows. A first sync, or an index that cannot be read to the end, reads them all.
	dir := filepath.Join(l.FeedDir(), "deps")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return Report{}, err
	}
	cursorPath := filepath.Join(dir, "go-index.json")
	var moved map[string]bool
	cursor := start.Add(-10 * time.Minute) // the index lags the proxy by minutes
	if gp, ok := byEco[deps.Go].(*GoProxy); ok {
		var c goCursor
		if data, err := os.ReadFile(cursorPath); err == nil && json.Unmarshal(data, &c) == nil && !c.Since.IsZero() {
			if m, last, complete, err := gp.Changed(ctx, c.Since); err == nil && complete {
				moved, cursor = m, last
			}
		}
	}

	reports := map[string]*EcoReport{}
	for _, r := range readers {
		reports[r.Ecosystem()] = &EcoReport{Ecosystem: r.Ecosystem(), Source: r.Source()}
	}
	next := Index{}
	var mu sync.Mutex
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(8)
	for _, k := range wanted {
		old := prev[k]
		if k.eco == deps.Go && moved != nil && !moved[k.name] && old != nil {
			next[k] = old
			reports[k.eco].Unchanged++
			continue
		}
		g.Go(func() error {
			r := byEco[k.eco]
			dated := map[string]bool{}
			for _, row := range old {
				if row.PublishedTS != nil {
					dated[row.Version] = true
				}
			}
			rels, err := r.Releases(gctx, Query{Name: k.name, Dated: dated})
			mu.Lock()
			defer mu.Unlock()
			rep := reports[k.eco]
			switch {
			case gctx.Err() != nil:
				return gctx.Err()
			case errors.Is(err, ErrNoMise):
				rep.Skipped++
				if old != nil {
					next[k] = old
				}
				return nil
			case err != nil:
				rep.Failed++
				if len(rep.Errors) < maxErrors {
					rep.Errors = append(rep.Errors, k.name+": "+err.Error())
				}
				if old != nil {
					next[k] = old
				}
				return nil
			}
			next[k] = merge(k, r.Source(), rels, old, start)
			rep.Packages++
			rep.Versions += len(next[k])
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return Report{}, err
	}
	// A package no target uses now keeps its rows, so a repository that comes back, or one
	// not in this sync, finds its dates.
	for k, rows := range prev {
		if _, ok := next[k]; !ok {
			next[k] = rows
		}
	}

	// Plan every target and log the updates it would propose now that are new.
	logged := map[[5]string]bool{}
	for _, s := range o.Shadow {
		logged[[5]string{s.Repo, s.Ecosystem, s.Name, s.From, s.To}] = true
	}
	var shadow []lake.DepsShadowRow
	for _, t := range o.Targets {
		for _, u := range Plan(t, next, start).Updates {
			id := [5]string{t.Repo, u.Ecosystem, u.Name, u.From, u.To}
			if u.Pending || logged[id] {
				continue
			}
			logged[id] = true
			shadow = append(shadow, lake.DepsShadowRow{Repo: t.Repo, Ecosystem: u.Ecosystem, Name: u.Name, From: u.From,
				To: u.To, PublishedTS: micros(u.Published), EligibleTS: u.Eligible.UnixMicro(), SeenTS: start.UnixMicro()})
		}
	}

	rows := next.Rows()
	if err := publish(ctx, l, rows, shadow); err != nil {
		return Report{}, err
	}
	if _, ok := byEco[deps.Go].(*GoProxy); ok {
		if data, err := json.Marshal(goCursor{Since: cursor}); err == nil {
			_ = atomicfile.Write(cursorPath, data)
		}
	}
	rep := Report{Versions: len(rows), Proposed: len(shadow), Seq: l.Current().Seq}
	for _, r := range readers {
		rep.Ecosystems = append(rep.Ecosystems, *reports[r.Ecosystem()])
	}
	return rep, nil
}

// merge turns a package's releases into rows, keeping when each version was first seen
// and its date when the registry did not give it again.
func merge(k key, source string, rels []Release, old []lake.PackageVersionRow, now time.Time) []lake.PackageVersionRow {
	before := make(map[string]lake.PackageVersionRow, len(old))
	for _, r := range old {
		before[r.Version] = r
	}
	out := make([]lake.PackageVersionRow, 0, len(rels))
	done := map[string]bool{}
	for _, rel := range rels {
		if rel.Version == "" || done[rel.Version] {
			continue
		}
		done[rel.Version] = true
		row := lake.PackageVersionRow{Ecosystem: k.eco, Name: k.name, Version: rel.Version,
			PublishedTS: micros(rel.Published), Yanked: rel.Yanked, Source: source, SeenTS: now.UnixMicro()}
		if b, ok := before[rel.Version]; ok {
			row.SeenTS = b.SeenTS
			if row.PublishedTS == nil {
				row.PublishedTS = b.PublishedTS
			}
		}
		out = append(out, row)
	}
	slices.SortFunc(out, func(a, b lake.PackageVersionRow) int { return deps.Compare(k.eco, a.Version, b.Version) })
	return out
}

// publish replaces package_versions and appends shadow to deps_shadow in one lake run.
func publish(ctx context.Context, l *lake.Lake, rows []lake.PackageVersionRow, shadow []lake.DepsShadowRow) (err error) {
	run, err := l.Begin(ctx)
	if err != nil {
		return err
	}
	pv := lake.NewTableWriter[lake.PackageVersionRow](l, run, lake.TablePackageVersions)
	var sw *lake.TableWriter[lake.DepsShadowRow]
	if len(shadow) > 0 {
		sw = lake.NewTableWriter[lake.DepsShadowRow](l, run, lake.TableDepsShadow)
	}
	closed := false
	defer func() {
		if err != nil {
			if !closed {
				pv.Abort()
				if sw != nil {
					sw.Abort()
				}
			}
			_ = run.Abort()
		}
	}()
	if _, err = pv.Write(rows...); err != nil {
		return err
	}
	if sw != nil {
		if _, err = sw.Write(shadow...); err != nil {
			return err
		}
	}
	closed = true
	if err = pv.Close(); err != nil {
		return err
	}
	if sw != nil {
		if err = sw.Close(); err != nil {
			return err
		}
	}
	// package_versions is replaced; deps_shadow, not in Replace, keeps its files and gains
	// the new one.
	return run.Publish(ctx, lake.ManifestChange{Replace: []string{lake.TablePackageVersions}})
}

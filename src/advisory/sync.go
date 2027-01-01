package advisory

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/inorbithr/ahto/src/filelock"
	"github.com/inorbithr/ahto/src/internal/httpcache"
	"github.com/inorbithr/ahto/src/lake"
)

// Options are a sync's choices.
type Options struct {
	// Feeds to download; nil means the defaults (Select(nil)). Feeds synced before and
	// not named are read again from the copy kept in feeds/, with no download, because a
	// sync replaces the advisory tables whole.
	Feeds []Feed
	// Offline reads only the copies kept in feeds/ and downloads nothing.
	Offline bool
	// Client downloads the feeds; nil means a client with a 10 minute timeout.
	Client *http.Client
	// Progress, when set, hears about each feed as it is fetched and read.
	Progress func(Progress)
	// Now is the clock; nil means time.Now.
	Now func() time.Time

	fetched map[string]fetched // what Download got, by feed name
}

// lockWait is how long a download waits for another one to end.
const lockWait = 30 * time.Minute

type fetched struct {
	httpcache.Copy
	took time.Duration
}

func (o Options) feeds() []Feed {
	if o.Feeds == nil {
		all, _ := Select(nil)
		return all
	}
	return o.Feeds
}

func (o Options) tell(p Progress) {
	if o.Progress != nil {
		o.Progress(p)
	}
}

func (o Options) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

// Download gets the feeds of o into dir (lake.Settings.FeedDir) and answers the options for
// Sync, which then needs no network. It needs no lake, so it runs before the write lock is
// taken: a crawl does not wait for a download. A feed that cannot be reached is no error;
// Sync reads the copy kept of it. Offline it does nothing.
func Download(ctx context.Context, dir string, o Options) (Options, error) {
	if o.Offline {
		return o, nil
	}
	client := o.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Minute}
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return o, err
	}
	// One download at a time: a copy and its ETag are two files, and the second one to come gets
	// "not modified" for what the first one got.
	lock, err := os.OpenFile(filepath.Join(dir, "download.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return o, err
	}
	defer func() { _ = lock.Close() }() // closing releases the lock
	if err := filelock.Lock(ctx, lock, lockWait); err != nil {
		return o, fmt.Errorf("advisory: another download of the feeds is running: %w", err)
	}
	o.fetched = map[string]fetched{}
	for _, f := range o.feeds() {
		start := o.now()
		o.tell(Progress{Feed: f.Name, Phase: "fetch"})
		c, err := httpcache.Fetch(ctx, client, dir, source(f), start)
		if err != nil {
			return o, err
		}
		o.fetched[f.Name] = fetched{c, o.now().Sub(start)}
	}
	return o, nil
}

// Progress is one step of a sync.
type Progress struct {
	Feed    string
	Phase   string // fetch, read or done
	Records int64  // rows read so far
	Status  string // when done: ok, unchanged or failed
	Error   string
}

// Report is what a sync did.
type Report struct {
	Sources    []lake.AdvisorySourceRow
	Advisories int64 // advisories written, after duplicates
	Duplicates int64 // records an earlier feed already gave (one advisory in two ecosystems)
	Skipped    int64 // records that did not decode
	Seq        int64 // the manifest the sync published
}

const flushRows = 4096

// batch buffers rows of one table and writes them in groups.
type batch[T any] struct {
	w      *lake.TableWriter[T]
	rows   []T
	closed bool
}

func (b *batch[T]) add(rows ...T) error {
	b.rows = append(b.rows, rows...)
	if len(b.rows) < flushRows {
		return nil
	}
	return b.flush()
}

func (b *batch[T]) flush() error {
	if len(b.rows) == 0 {
		return nil
	}
	_, err := b.w.Write(b.rows...)
	b.rows = b.rows[:0]
	return err
}

func (b *batch[T]) close() error {
	b.closed = true
	return errors.Join(b.flush(), b.w.Close())
}

func (b *batch[T]) abort() {
	if !b.closed {
		b.w.Abort()
	}
}

func newBatch[T any](l *lake.Lake, r *lake.Run, table string) *batch[T] {
	return &batch[T]{w: lake.NewTableWriter[T](l, r, table)}
}

// Sync downloads the feeds, reads them and replaces every advisory table in one lake run.
// The lake must be open for writing. A feed that fails to download is read from the copy
// kept before (status failed, with the error); only a canceled context, a lake error or
// every feed failing with no copy fails the sync, and then the lake is left as it was.
func Sync(ctx context.Context, l *lake.Lake, o Options) (Report, error) {
	dir := l.FeedDir()
	var err error
	if o.fetched == nil {
		if o, err = Download(ctx, dir, o); err != nil {
			return Report{}, err
		}
	}
	// The named feeds, then the known feeds read before and not named now.
	want := o.feeds()
	jobs := slices.Clone(want)
	for _, f := range Feeds {
		if !slices.ContainsFunc(want, func(w Feed) bool { return w.Name == f.Name }) {
			if _, ok := httpcache.Local(dir, source(f)); ok {
				jobs = append(jobs, f)
			}
		}
	}

	run, err := l.Begin(ctx)
	if err != nil {
		return Report{}, err
	}
	adv := newBatch[lake.AdvisoryRow](l, run, lake.TableAdvisories)
	evs := newBatch[lake.AdvisoryEventRow](l, run, lake.TableAdvisoryEvents)
	vers := newBatch[lake.AdvisoryVersionRow](l, run, lake.TableAdvisoryVersion)
	refs := newBatch[lake.AdvisoryRefRow](l, run, lake.TableAdvisoryRefs)
	kev := newBatch[lake.KEVRow](l, run, lake.TableKEV)
	epss := newBatch[lake.EPSSRow](l, run, lake.TableEPSS)
	src := newBatch[lake.AdvisorySourceRow](l, run, lake.TableAdvisorySources)
	done := false
	defer func() {
		if !done {
			for _, a := range []interface{ abort() }{adv, evs, vers, refs, kev, epss, src} {
				a.abort()
			}
			_ = run.Abort()
		}
	}()

	var rep Report
	seen := map[string]bool{}
	read := 0
	for _, f := range jobs {
		start := o.now()
		c, ok := o.fetched[f.Name]
		if !ok {
			if c.Copy, ok = httpcache.Local(dir, source(f)); !ok {
				c.Status, c.Err = httpcache.Failed, errors.New("no copy kept; sync once online")
			}
		} else if c.Path == "" { // another sync may have got it since
			if kept, ok := httpcache.Local(dir, source(f)); ok {
				c.Path, c.Meta = kept.Path, kept.Meta
			}
		}
		var n int64
		if c.Path != "" {
			o.tell(Progress{Feed: f.Name, Phase: "read", Status: c.Status})
			n, err = readFeed(ctx, f, c.Path, seen, &rep, adv, evs, vers, refs, kev, epss, func(k int64) {
				o.tell(Progress{Feed: f.Name, Phase: "read", Records: k})
			})
			if ctx.Err() != nil {
				return rep, ctx.Err()
			}
			if err != nil {
				// A table writer error means the lake cannot take rows; stop.
				if errors.Is(err, errWrite) {
					return rep, err
				}
				c.Status, c.Err = httpcache.Failed, err
			} else {
				read++
			}
		}
		row := lake.AdvisorySourceRow{
			Name: f.Name, URL: cmp.Or(c.Meta.URL, f.URL), ETag: c.Meta.ETag, Fetched: c.Meta.Fetched, Changed: c.Meta.Changed,
			Bytes: c.Meta.Bytes, Records: n, Status: c.Status, Duration: (c.took + o.now().Sub(start)).Microseconds(),
		}
		if c.Err != nil {
			msg := c.Err.Error()
			row.Error = &msg
		}
		rep.Sources = append(rep.Sources, row)
		if err := src.add(row); err != nil {
			return rep, err
		}
		o.tell(Progress{Feed: f.Name, Phase: "done", Records: n, Status: row.Status, Error: deref(row.Error)})
	}
	if read == 0 {
		return rep, fmt.Errorf("advisory: no feed could be read: %s", firstError(rep.Sources))
	}
	for _, b := range []interface{ close() error }{adv, evs, vers, refs, kev, epss, src} {
		if err := b.close(); err != nil {
			return rep, err
		}
	}
	if err := run.Publish(ctx, lake.ManifestChange{Replace: lake.AdvisoryTables}); err != nil {
		return rep, err
	}
	done = true
	rep.Seq = l.Current().Seq
	return rep, nil
}

// Reread replaces the advisory tables from the copies kept of the feeds, with no download:
// what rows stored before a column was added need to get it. sources are the feeds of the
// last sync. It answers false, and changes nothing, when the copy of a feed that gave rows
// is gone, since a sync replaces the tables whole and would drop that feed.
func Reread(ctx context.Context, l *lake.Lake, sources []lake.AdvisorySourceRow) (Report, bool, error) {
	for _, s := range sources {
		if s.Records == 0 {
			continue
		}
		i := slices.IndexFunc(Feeds, func(f Feed) bool { return f.Name == s.Name })
		if i < 0 {
			return Report{}, false, nil
		}
		if _, ok := httpcache.Local(l.FeedDir(), source(Feeds[i])); !ok {
			return Report{}, false, nil
		}
	}
	// No feed named: every copy kept is read again, and a feed never synced is not asked for.
	rep, err := Sync(ctx, l, Options{Feeds: []Feed{}, Offline: true})
	return rep, err == nil, err
}

// errWrite marks an error from a lake table writer.
var errWrite = errors.New("advisory: lake write")

func wrapWrite(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %w", errWrite, err)
}

// readFeed reads one feed's copy into the batches and returns its record count. KEV and
// EPSS are read whole before any row is written; an OSV zip is read record by record.
func readFeed(ctx context.Context, f Feed, path string, seen map[string]bool, rep *Report,
	adv *batch[lake.AdvisoryRow], evs *batch[lake.AdvisoryEventRow], vers *batch[lake.AdvisoryVersionRow],
	refs *batch[lake.AdvisoryRefRow], kev *batch[lake.KEVRow], epss *batch[lake.EPSSRow], progress func(int64),
) (int64, error) {
	switch f.Kind {
	case KEV:
		rows, err := readKEV(path)
		if err != nil {
			return 0, err
		}
		return int64(len(rows)), wrapWrite(kev.add(rows...))
	case EPSS:
		rows, err := readEPSS(path)
		if err != nil {
			return 0, err
		}
		return int64(len(rows)), wrapWrite(epss.add(rows...))
	}
	var n int64
	_, skipped, err := readOSV(ctx, path, f.Name, func(r rows) error {
		if seen[r.adv.AdvisoryID] {
			rep.Duplicates++
			return nil
		}
		seen[r.adv.AdvisoryID] = true
		n++
		rep.Advisories++
		if n%2000 == 0 {
			progress(n)
		}
		return wrapWrite(errors.Join(adv.add(r.adv), evs.add(r.events...), vers.add(r.versions...), refs.add(r.refs...)))
	})
	rep.Skipped += skipped
	return n, err
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func firstError(rows []lake.AdvisorySourceRow) string {
	for _, r := range rows {
		if r.Error != nil {
			return r.Name + ": " + *r.Error
		}
	}
	return "no feeds"
}

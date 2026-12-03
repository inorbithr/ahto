package lake

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/inorbithr/ahto/src/internal/atomicfile"
)

// tableName is what a table or seen key may be called: it becomes a directory name. It
// fits a derived table's seen key, fn_ and 60 characters then "-sha256".
var tableName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,71}$`)

// Run is one crawl's writes. Its files are staged under runs/<run_id>/ and appear in the
// lake only when Publish commits a new manifest; a run that never publishes leaves
// nothing behind after recovery.
type Run struct {
	lake   *Lake
	id     string
	dir    string
	tables []staged
	seen   map[string]string
	n      map[string]int
	done   bool
	mu     sync.Mutex // guards tables and n, so parallel writers can stage files
}

type staged struct{ table, name string }

// ManifestChange is what a run changes besides adding its table files.
type ManifestChange struct {
	// Repos replaces the state of these repositories.
	Repos map[string]RepoState
	// Seen maps a seen key ("commit-sha1") to a file the run staged with Run.Seen; it
	// replaces the lake's file for that key.
	Seen map[string]string
	// Replace names tables whose files are replaced by the run's files of that table,
	// as compaction and storage gc do. The old files stay on disk until recovery deletes
	// them (Lake.Open, orphanAge).
	Replace []string
	// Drop names, by table, files of the table the run's files of that table replace; the
	// table's other files stay. Each path must be one of the table's files.
	Drop map[string][]string
	// Forget drops these repositories from the manifest.
	Forget []string
	// Functions sets the function version of these derived tables (Manifest.Functions).
	Functions map[string]string
}

// publishHook, when set by a test, runs before each publish step and may fail it.
var publishHook func(step int) error

// Publish steps, in order (atlas/rfc/0004, Crash safety).
const (
	stepData     = 1 // rename table files into data/
	stepIndex    = 2 // rename seen files into index/
	stepManifest = 3 // write manifest/m-<seq>.json
	stepCurrent  = 4 // point manifest/current at it: the commit point
	stepCleanup  = 5 // delete runs/<run_id>/
)

// Begin starts a run. The lake must be open for writing.
func (l *Lake) Begin(ctx context.Context) (*Run, error) {
	if l.mode != Write || l.lock == nil {
		return nil, errors.New("lake: a run needs the lake open for writing")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return nil, err
	}
	r := &Run{lake: l, id: id.String(), dir: path.Join(runsDir, id.String()), seen: map[string]string{}, n: map[string]int{}}
	if err := l.root.MkdirAll(r.dir, 0o750); err != nil {
		return nil, fmt.Errorf("lake: %w", err)
	}
	return r, nil
}

// ID is the run's id, a UUID v7.
func (r *Run) ID() string { return r.id }

// Table returns the staging name of a new file of the table, for parquet.Create on the
// lake's Store. A table may have several files in one run. It is safe to call from
// several goroutines.
func (r *Run) Table(table string) (string, error) {
	if !tableName.MatchString(table) {
		return "", fmt.Errorf("lake: table name %q is not valid", table)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.n[table]++
	name := path.Join(r.dir, table, strconv.Itoa(r.n[table])+".parquet")
	r.tables = append(r.tables, staged{table: table, name: name})
	return name, nil
}

// Dir is the run's staging directory, relative to the lake directory.
func (r *Run) Dir() string { return r.dir }

// AddFile stages a Parquet file of the table that another writer, such as DuckDB's COPY,
// wrote under Dir. Files publish in the order they were added.
func (r *Run) AddFile(table, name string) error {
	if !tableName.MatchString(table) {
		return fmt.Errorf("lake: table name %q is not valid", table)
	}
	if !strings.HasPrefix(name, r.dir+"/") || path.Clean(name) != name {
		return fmt.Errorf("lake: file %q is not in the run's directory %s", name, r.dir)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tables = append(r.tables, staged{table: table, name: name})
	return nil
}

// Seen returns the staging name of the run's new seen file for a key such as
// "commit-sha1".
func (r *Run) Seen(key string) (string, error) {
	if !tableName.MatchString(key) {
		return "", fmt.Errorf("lake: seen key %q is not valid", key)
	}
	name := path.Join(r.dir, "seen-"+key+".seen")
	r.seen[key] = name
	return name, nil
}

// Publish moves the run's files into the lake and commits a manifest that names them.
// Until manifest/current is replaced, a crash leaves the lake at its old manifest.
func (r *Run) Publish(ctx context.Context, c ManifestChange) error {
	if r.done {
		return errors.New("lake: run already finished")
	}
	l, root := r.lake, r.lake.root
	next := l.current.clone()
	next.Seq, next.ParentSeq = l.current.Seq+1, l.current.Seq
	next.SchemaVersion, next.LakeID, next.RunIDs = SchemaVersion, l.id, []string{r.id}
	next.CreatedTS = l.now().UTC().UnixMicro()

	step := func(n int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if publishHook != nil {
			return publishHook(n)
		}
		return nil
	}

	if err := step(stepData); err != nil {
		return err
	}
	for _, t := range c.Replace {
		delete(next.Tables, t)
	}
	for t, paths := range c.Drop {
		keep := next.Tables[t][:0:0]
		gone := map[string]bool{}
		for _, p := range paths {
			gone[p] = true
		}
		for _, f := range next.Tables[t] {
			if gone[f.Path] {
				delete(gone, f.Path)
			} else {
				keep = append(keep, f)
			}
		}
		if len(gone) > 0 {
			return fmt.Errorf("lake: drop %d files %s does not have", len(gone), t)
		}
		next.Tables[t] = keep
	}
	dirs := map[string]bool{}
	for i, s := range r.tables {
		rows, size, err := l.store.Stat(s.name)
		if errors.Is(err, fs.ErrNotExist) {
			continue // a writer that was aborted, or never written
		}
		if err != nil {
			return fmt.Errorf("lake: %w", err)
		}
		if rows == 0 {
			continue
		}
		dst := path.Join(dataDir, s.table, fmt.Sprintf("%08d-%s-%06d.parquet", next.Seq, r.id, i+1))
		if err := root.MkdirAll(path.Dir(dst), 0o750); err != nil {
			return fmt.Errorf("lake: %w", err)
		}
		if err := root.Rename(s.name, dst); err != nil {
			return fmt.Errorf("lake: %w", err)
		}
		dirs[path.Dir(dst)] = true
		next.Tables[s.table] = append(next.Tables[s.table], File{Path: dst, Rows: rows, Bytes: size})
	}

	if err := step(stepIndex); err != nil {
		return err
	}
	for key, src := range c.Seen {
		staged, ok := r.seen[key]
		if !ok || staged != src {
			return fmt.Errorf("lake: seen file %q for %q was not staged by this run", src, key)
		}
		dst := path.Join(indexDir, fmt.Sprintf("%s-%d.seen", key, next.Seq))
		if err := root.Rename(src, dst); err != nil {
			return fmt.Errorf("lake: %w", err)
		}
		dirs[indexDir] = true
		next.Seen[key] = dst
	}
	for d := range dirs {
		if err := atomicfile.SyncDir(root, d); err != nil {
			return fmt.Errorf("lake: %w", err)
		}
	}
	for id, st := range c.Repos {
		next.Repos[id] = st
	}
	for _, id := range c.Forget {
		delete(next.Repos, id)
	}
	for t, v := range c.Functions {
		if next.Functions == nil {
			next.Functions = map[string]string{}
		}
		next.Functions[t] = v
	}

	if err := step(stepManifest); err != nil {
		return err
	}
	b, err := next.encode()
	if err != nil {
		return fmt.Errorf("lake: %w", err)
	}
	if err := atomicfile.WriteInShared(root, path.Join(manifestDir, manifestName(next.Seq)), b); err != nil {
		return fmt.Errorf("lake: %w", err)
	}

	if err := step(stepCurrent); err != nil {
		return err
	}
	if err := atomicfile.WriteInShared(root, currentFile, []byte(manifestName(next.Seq)+"\n")); err != nil {
		return fmt.Errorf("lake: %w", err)
	}
	next.Checksum, _ = next.sum()
	l.current = next
	r.done = true

	if err := step(stepCleanup); err != nil {
		return err
	}
	if err := root.RemoveAll(r.dir); err != nil {
		return fmt.Errorf("lake: published, but cleaning %s failed: %w", r.dir, err)
	}
	return nil
}

// Abort drops the run's staged files. It does nothing after a publish.
func (r *Run) Abort() error {
	if r.done {
		return nil
	}
	r.done = true
	if err := r.lake.root.RemoveAll(r.dir); err != nil {
		return fmt.Errorf("lake: %w", err)
	}
	return nil
}

package lake

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/inorbithr/ahto/src/adapters/parquet"
	"github.com/inorbithr/ahto/src/filelock"
	"github.com/inorbithr/ahto/src/internal/atomicfile"
	"github.com/inorbithr/ahto/src/lake/lakedir"
)

// The lake's layout (atlas/rfc/0004, Storage layout). Every name is relative to the lake
// directory, which is opened as an os.Root so no name can leave it.
const (
	markerFile  = lakedir.Marker
	lockFile    = "lock"
	manifestDir = "manifest"
	currentFile = lakedir.Current
	gitDir      = "git"
	dataDir     = "data"
	indexDir    = "index"
	runsDir     = "runs"
	tmpDir      = "tmp"
	feedDir     = "feeds"
)

// ErrLocked is returned when another ahto process holds the lake's write lock.
var ErrLocked = errors.New("lake: another ahto process is writing this lake")

// ErrNoLake is returned when a lake opened for reading does not exist yet.
var ErrNoLake = errors.New("lake: no lake here yet; the first crawl creates it")

// Mode is how a lake is opened.
type Mode uint8

const (
	// Read takes no lock and changes nothing.
	Read Mode = iota
	// Write creates the lake when it is missing, takes the lock and runs recovery.
	Write
)

// marker is the LAKE file.
type marker struct {
	LakeID string `json:"lake_id"`
	Format int    `json:"format"`
}

// parseMarker is the one parse of a LAKE file; a marker with no lake id is not valid.
func parseMarker(b []byte) (marker, error) {
	var m marker
	if err := json.Unmarshal(b, &m); err != nil {
		return marker{}, err
	}
	if m.LakeID == "" {
		return marker{}, errors.New("no lake_id")
	}
	return m, nil
}

// Lake is an open lake directory.
type Lake struct {
	settings Settings
	mode     Mode
	store    *parquet.Store
	root     *os.Root
	lock     *os.File
	id       string
	current  Manifest
	now      func() time.Time
}

// Open opens the lake of the settings. In Write mode it creates the lake when it is
// missing, takes the lock (failing with ErrLocked, or waiting LockTimeout) and recovers
// what a crashed run left.
func Open(ctx context.Context, s Settings, mode Mode) (*Lake, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	// git runs in other folders and gets paths below the lake, so they are absolute.
	dir, err := filepath.Abs(s.Dir)
	if err != nil {
		return nil, fmt.Errorf("lake: %w", err)
	}
	s.Dir = dir
	if mode == Read {
		if _, err := os.Stat(s.Dir); errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNoLake
		}
	}
	store, err := parquet.Open(ctx, s.Parquet.store(s.Dir, mode == Write))
	if err != nil {
		return nil, fmt.Errorf("lake: %w", err)
	}
	l := &Lake{settings: s, mode: mode, store: store, root: store.Root(), now: time.Now}
	if err := l.open(ctx); err != nil {
		_ = l.Close()
		return nil, err
	}
	return l, nil
}

func (l *Lake) open(ctx context.Context) error {
	if l.mode == Write {
		f, err := l.root.OpenFile(lockFile, os.O_RDWR|os.O_CREATE, 0o600)
		if err != nil {
			return fmt.Errorf("lake: %w", err)
		}
		if err := filelock.Lock(ctx, f, l.settings.LockTimeout); err != nil {
			defer func() { _ = f.Close() }()
			if errors.Is(err, filelock.ErrBusy) {
				if pid := filelock.Holder(f); pid != "" {
					return fmt.Errorf("%w (pid %s holds it)", ErrLocked, pid)
				}
				return ErrLocked
			}
			return err
		}
		l.lock = f
		filelock.MarkHolder(f)
		for _, d := range []string{manifestDir, gitDir, dataDir, indexDir, runsDir, tmpDir} {
			if err := l.root.MkdirAll(d, 0o750); err != nil {
				return fmt.Errorf("lake: %w", err)
			}
		}
	}
	if err := l.readMarker(); err != nil {
		return err
	}
	if l.mode == Write {
		if err := recoverLake(l.root, l.id, l.now()); err != nil {
			return err
		}
	}
	m, err := loadCurrent(l.root, l.id)
	if err != nil {
		return err
	}
	if m.SchemaVersion > SchemaVersion {
		return fmt.Errorf("lake: schema version %d is newer than this ahto's %d; upgrade ahto", m.SchemaVersion, SchemaVersion)
	}
	l.current = m
	return nil
}

// readMarker reads the LAKE file, writing it first for a new lake in Write mode.
func (l *Lake) readMarker() error {
	b, err := l.root.ReadFile(markerFile)
	if errors.Is(err, fs.ErrNotExist) && l.mode == Write {
		if entries, _ := fs.ReadDir(l.root.FS(), dataDir); len(entries) > 0 {
			return errors.New("lake: the LAKE marker is missing but data/ is not empty; refusing to start a new lake over it")
		}
		id, uerr := uuid.NewV7()
		if uerr != nil {
			return uerr
		}
		b, err = json.Marshal(marker{LakeID: id.String(), Format: Format})
		if err == nil {
			err = atomicfile.WriteInShared(l.root, markerFile, append(b, '\n'))
		}
	}
	if errors.Is(err, fs.ErrNotExist) {
		// A gateway makes cache/ before the first crawl makes the lake: with no data
		// either, the folder is a lake not made yet, as when it is missing (Open).
		if entries, _ := fs.ReadDir(l.root.FS(), dataDir); len(entries) == 0 && l.mode == Read {
			return ErrNoLake
		}
		return fmt.Errorf("lake: %s is not a lake: it has no LAKE marker", l.root.Name())
	}
	if err != nil {
		return fmt.Errorf("lake: %w", err)
	}
	m, err := parseMarker(b)
	if err != nil {
		return fmt.Errorf("lake: the LAKE marker is not valid: %w", err)
	}
	if m.Format != Format {
		return fmt.Errorf("lake: format %d is not %d, the one this ahto writes", m.Format, Format)
	}
	l.id = m.LakeID
	return nil
}

// loadCurrent reads the manifest that manifest/current names. A lake with no manifest
// yet has an empty one at sequence 0.
func loadCurrent(root *os.Root, lakeID string) (Manifest, error) {
	b, err := root.ReadFile(currentFile)
	if errors.Is(err, fs.ErrNotExist) {
		if seq, _ := manifestSeqs(root.FS()); len(seq) == 0 {
			return emptyManifest(lakeID), nil
		}
	}
	if err != nil {
		return Manifest{}, fmt.Errorf("lake: %s: %w", currentFile, err)
	}
	return readManifest(root, strings.TrimSpace(string(b)), lakeID)
}

func emptyManifest(lakeID string) Manifest {
	return Manifest{Format: Format, SchemaVersion: SchemaVersion, LakeID: lakeID,
		Tables: map[string][]File{}, Seen: map[string]string{}, Repos: map[string]RepoState{}}
}

// Close releases the lock and closes the directory.
func (l *Lake) Close() error {
	var errs []error
	if l.lock != nil {
		errs = append(errs, filelock.Unlock(l.lock), l.lock.Close())
		l.lock = nil
	}
	if l.store != nil {
		errs = append(errs, l.store.Close())
		l.store = nil
	}
	return errors.Join(errs...)
}

// ID is the lake's id, from its LAKE marker.
func (l *Lake) ID() string { return l.id }

// Dir is the lake directory.
func (l *Lake) Dir() string { return l.root.Name() }

// TmpDir is the absolute path of tmp/, the lake's scratch folder: a write open empties it,
// and the query engine spills into folders of its own under it (query.spillFolder).
func (l *Lake) TmpDir() string { return TmpDir(l.root.Name()) }

// TmpDir is tmp/ of the lake in dir; empty when dir is.
func TmpDir(dir string) string {
	if dir == "" {
		return ""
	}
	return path.Join(dir, tmpDir)
}

// FeedDir is the absolute path of feeds/, where `ahto security sync` keeps the last copy
// of each advisory feed it downloaded with its ETag. Recovery leaves it alone: a sync
// that fails to download a feed reads the copy kept here instead.
func (l *Lake) FeedDir() string { return l.settings.FeedDir() }

// FeedDir is Lake.FeedDir of the settings' lake, for a download that does not hold the lake open.
func (s Settings) FeedDir() string { return filepath.Join(s.Dir, feedDir) }

// Settings are the settings the lake was opened with.
func (l *Lake) Settings() Settings { return l.settings }

// Current is the manifest the lake was at when opened, or after the last publish.
func (l *Lake) Current() Manifest { return l.current.clone() }

// CurrentName is the file name of the manifest the lake was opened at, as
// lakedir.Current names it; "" for a lake with none published yet.
func (l *Lake) CurrentName() string {
	if l.current.Seq == 0 {
		return ""
	}
	return manifestName(l.current.Seq)
}

// Store is the lake directory as a Parquet store, for reading published files.
func (l *Lake) Store() *parquet.Store { return l.store }

// MirrorDir is the absolute path of a repository's bare mirror, git/<repo_id>.git. The
// id is a lower-case UUID or hex hash; anything else is refused, so the name cannot
// leave git/.
func (l *Lake) MirrorDir(repoID string) (string, error) {
	if repoID == "" || strings.Trim(repoID, "0123456789abcdef-") != "" || strings.Trim(repoID, "-") == "" {
		return "", fmt.Errorf("lake: repository id %q is not a lower-case UUID or hex id", repoID)
	}
	return path.Join(l.root.Name(), gitDir, repoID+".git"), nil
}

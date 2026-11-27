package syncer

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/inorbithr/ahto/src/lake"
)

// ScheduleFile is the file in the lake directory that holds the sync intervals. It is not
// part of the lake's tables: a lake copied without it keeps its data and loses only the
// schedule.
const ScheduleFile = "sync.json"

// Bounds of a sync interval. Zero turns the schedule off.
const (
	MinInterval = lake.MinSyncInterval
	MaxInterval = lake.MaxSyncInterval
)

// scheduleDoc is ScheduleFile.
type scheduleDoc struct {
	Version int                      `json:"version"`
	Repos   map[string]scheduleEntry `json:"repos"`
}

type scheduleEntry struct {
	IntervalSeconds int64 `json:"interval_seconds"`
}

// schedule is the sync interval of each repository, kept in ScheduleFile. A repository
// with no entry syncs every def (lake.sync_interval); an entry of 0 turns it off. Another
// process may write the file too (`ahto crawl --sync-every` while `ahto serve` runs), so
// each use reads it again when its modification time or size changed.
type schedule struct {
	path string
	def  time.Duration
	mu   sync.Mutex
	doc  scheduleDoc
	seen fs.FileInfo // the file as last read or written; nil when it did not exist
}

func loadSchedule(dir string, def time.Duration) (*schedule, error) {
	s := &schedule{path: filepath.Join(dir, ScheduleFile), def: def, doc: scheduleDoc{Version: 1, Repos: map[string]scheduleEntry{}}}
	if err := s.reload(); err != nil {
		return nil, err
	}
	return s, nil
}

// StoreInterval sets a repository's own sync interval in the lake directory dir, as
// SetSyncSchedule does on a running server, which sees the change on its next tick.
func StoreInterval(dir, repoID string, d time.Duration) error {
	s, err := loadSchedule(dir, 0)
	if err != nil {
		return err
	}
	return s.set(repoID, d)
}

// reload reads the file again when it changed since it was last seen; s.mu is held, or s
// is not shared yet. A file that cannot be read keeps the intervals already known.
func (s *schedule) reload() error {
	fi, err := os.Stat(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if s.seen != nil && fi.ModTime().Equal(s.seen.ModTime()) && fi.Size() == s.seen.Size() {
		return nil
	}
	b, err := os.ReadFile(s.path)
	if err != nil {
		return err
	}
	doc := scheduleDoc{}
	if err := json.Unmarshal(b, &doc); err != nil {
		return fmt.Errorf("%s: %w", ScheduleFile, err)
	}
	if doc.Repos == nil {
		doc.Repos = map[string]scheduleEntry{}
	}
	s.doc, s.seen = doc, fi
	return nil
}

// CheckInterval says why d is not a sync interval.
func CheckInterval(d time.Duration) error {
	if d != 0 && (d < MinInterval || d > MaxInterval) {
		return fmt.Errorf("a sync interval is 0 (off) or between %s and %s, not %s", MinInterval, MaxInterval, d)
	}
	return nil
}

// interval is the repository's own interval, else the default.
func (s *schedule) interval(repoID string) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.reload()
	if e, ok := s.doc.Repos[repoID]; ok {
		return time.Duration(e.IntervalSeconds) * time.Second
	}
	return s.def
}

// active says whether any repository may be due: a default, or an entry above 0.
func (s *schedule) active() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.reload()
	if s.def > 0 {
		return true
	}
	for _, e := range s.doc.Repos {
		if e.IntervalSeconds > 0 {
			return true
		}
	}
	return false
}

// set stores d for the repository, 0 among them (off), and writes the file at once.
func (s *schedule) set(repoID string, d time.Duration) error {
	if err := CheckInterval(d); err != nil {
		return err
	}
	return s.change(repoID, func() { s.doc.Repos[repoID] = scheduleEntry{IntervalSeconds: int64(d / time.Second)} })
}

// drop forgets the repository's own interval, for a removed repository.
func (s *schedule) drop(repoID string) error {
	return s.change(repoID, func() { delete(s.doc.Repos, repoID) })
}

// change applies edit to the repository's entry and writes the file, or undoes it.
func (s *schedule) change(repoID string, edit func()) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reload(); err != nil {
		return err
	}
	old, had := s.doc.Repos[repoID]
	edit()
	if err := s.write(); err != nil {
		if had {
			s.doc.Repos[repoID] = old
		} else {
			delete(s.doc.Repos, repoID)
		}
		return err
	}
	return nil
}

// write replaces the file through a temporary one, so a crash leaves the old or the new.
func (s *schedule) write() error {
	b, err := json.MarshalIndent(s.doc, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ScheduleFile+".*.tmp")
	if err != nil {
		return err
	}
	_, err = tmp.Write(append(b, '\n'))
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), s.path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	if fi, err := os.Stat(s.path); err == nil {
		s.seen = fi
	}
	return nil
}

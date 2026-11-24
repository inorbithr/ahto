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

	"github.com/0x19/ahto/src/lake"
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
// with no entry syncs every def (lake.sync_interval); an entry of 0 turns it off.
type schedule struct {
	path string
	def  time.Duration
	mu   sync.Mutex
	doc  scheduleDoc
}

func loadSchedule(dir string, def time.Duration) (*schedule, error) {
	s := &schedule{path: filepath.Join(dir, ScheduleFile), def: def, doc: scheduleDoc{Version: 1, Repos: map[string]scheduleEntry{}}}
	b, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &s.doc); err != nil {
		return nil, fmt.Errorf("%s: %w", ScheduleFile, err)
	}
	if s.doc.Repos == nil {
		s.doc.Repos = map[string]scheduleEntry{}
	}
	return s, nil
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
	if e, ok := s.doc.Repos[repoID]; ok {
		return time.Duration(e.IntervalSeconds) * time.Second
	}
	return s.def
}

// active says whether any repository may be due: a default, or an entry above 0.
func (s *schedule) active() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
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
	}
	return err
}

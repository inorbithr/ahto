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
)

// ScheduleFile is the file in the lake directory that holds the sync intervals. It is not
// part of the lake's tables: a lake copied without it keeps its data and loses only the
// schedule.
const ScheduleFile = "sync.json"

// Bounds of a sync interval. Zero turns the schedule off.
const (
	MinInterval = time.Minute
	MaxInterval = 30 * 24 * time.Hour
)

// scheduleDoc is ScheduleFile.
type scheduleDoc struct {
	Version int                      `json:"version"`
	Repos   map[string]scheduleEntry `json:"repos"`
}

type scheduleEntry struct {
	IntervalSeconds int64 `json:"interval_seconds"`
}

// schedule is the sync interval of each repository, kept in ScheduleFile.
type schedule struct {
	path string
	mu   sync.Mutex
	doc  scheduleDoc
}

func loadSchedule(dir string) (*schedule, error) {
	s := &schedule{path: filepath.Join(dir, ScheduleFile), doc: scheduleDoc{Version: 1, Repos: map[string]scheduleEntry{}}}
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

func (s *schedule) interval(repoID string) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return time.Duration(s.doc.Repos[repoID].IntervalSeconds) * time.Second
}

func (s *schedule) all() map[string]time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]time.Duration, len(s.doc.Repos))
	for id, e := range s.doc.Repos {
		out[id] = time.Duration(e.IntervalSeconds) * time.Second
	}
	return out
}

// set stores d for the repository, zero removes it, and writes the file at once.
func (s *schedule) set(repoID string, d time.Duration) error {
	if err := CheckInterval(d); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old, had := s.doc.Repos[repoID]
	if d == 0 {
		delete(s.doc.Repos, repoID)
	} else {
		s.doc.Repos[repoID] = scheduleEntry{IntervalSeconds: int64(d / time.Second)}
	}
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

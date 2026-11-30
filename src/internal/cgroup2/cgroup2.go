// Package cgroup2 reads and ends cgroup v2 groups through their files: whether a group
// still holds a process, waiting for it to empty, and killing and removing it. The
// sandbox host and its guest agent share it.
package cgroup2

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// poll is how often WaitEmpty reads cgroup.events.
const poll = 10 * time.Millisecond

// Populated says whether the group at dir holds a process. A group that is gone holds
// none.
func Populated(dir string) (bool, error) {
	b, err := os.ReadFile(filepath.Join(dir, "cgroup.events"))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("cgroup2: %w", err)
	}
	for line := range strings.SplitSeq(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "populated "); ok {
			return v != "0", nil
		}
	}
	return false, fmt.Errorf("cgroup2: %s/cgroup.events has no populated line", dir)
}

// WaitEmpty waits until the group at dir holds no process, or ctx ends.
func WaitEmpty(ctx context.Context, dir string) error {
	t := time.NewTicker(poll)
	defer t.Stop()
	for {
		busy, err := Populated(dir)
		if err != nil || !busy {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("cgroup2: %s still holds processes: %w", dir, context.Cause(ctx))
		case <-t.C:
		}
	}
}

// Kill kills every process in the group at dir, waits at most wait (or until ctx ends)
// for it to empty and removes it. A group that is gone is fine.
func Kill(ctx context.Context, dir string, wait time.Duration) error {
	err := os.WriteFile(filepath.Join(dir, "cgroup.kill"), []byte("1"), 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("cgroup2: kill %s: %w", dir, err)
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	if err := WaitEmpty(ctx, dir); err != nil {
		return err
	}
	if err := os.Remove(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("cgroup2: remove %s: %w", dir, err)
	}
	return nil
}

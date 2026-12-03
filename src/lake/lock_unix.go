//go:build unix

package lake

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"syscall"
	"time"

	"github.com/rs/zerolog"
)

// lockPoll is how often a waiting writer tries the lock again.
const lockPoll = 100 * time.Millisecond

// lockNote is how often a waiting writer says it is still waiting.
const lockNote = 5 * time.Minute

// lock takes an exclusive flock on f. It fails with ErrLocked at once when wait is 0,
// else after wait. A writer that waits says so in the log when it starts waiting and
// every lockNote after, naming the process that holds the lock (holder).
func lock(ctx context.Context, f *os.File, wait time.Duration) error {
	start := time.Now()
	deadline := start.Add(wait)
	var note time.Time
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) //nolint:gosec // a file descriptor fits an int
		if err == nil {
			if !note.IsZero() {
				zerolog.Ctx(ctx).Info().Dur("waited", time.Since(start)).Msg("lake: took the write lock")
			}
			return nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return err
		}
		if !time.Now().Before(deadline) {
			if pid := holder(f); pid != "" {
				return fmt.Errorf("%w (pid %s holds it)", ErrLocked, pid)
			}
			return ErrLocked
		}
		if time.Since(note) >= lockNote {
			ev := zerolog.Ctx(ctx).Info().Str("holder_pid", holder(f)).Dur("waited", time.Since(start).Round(time.Second))
			if note.IsZero() {
				ev.Dur("wait", wait).Msg("lake: waiting for another ahto process to release the write lock")
			} else {
				ev.Msg("lake: still waiting for the write lock")
			}
			note = time.Now()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(lockPoll, time.Until(deadline))):
		}
	}
}

// unlock releases the flock; closing the file releases it too.
func unlock(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN) //nolint:gosec // a file descriptor fits an int
}

// markHolder writes this process's id into the lock file it holds, so a writer that has
// to wait can name it. A failure only loses that name.
func markHolder(f *os.File) {
	if f.Truncate(0) == nil {
		_, _ = f.WriteAt(strconv.AppendInt(nil, int64(os.Getpid()), 10), 0)
	}
}

// holder is the process id that markHolder wrote, or "" when there is none.
func holder(f *os.File) string {
	var b [20]byte
	n, _ := f.ReadAt(b[:], 0)
	if _, err := strconv.Atoi(string(b[:n])); err != nil {
		return ""
	}
	return string(b[:n])
}

// LockFile takes an exclusive flock on f for another package that needs one (a bundle
// fetch takes it on a lock file beside its destination). Closing f releases it.
func LockFile(ctx context.Context, f *os.File, wait time.Duration) error { return lock(ctx, f, wait) }

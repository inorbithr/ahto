// Package filelock is the one exclusive file lock of ahto: flock on unix, LockFileEx on
// Windows. The lake, bundle fetches, the agent key and the p2p membership log take it. It
// is a package of its own so one that needs a lock does not pull in the lake.
package filelock

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"strconv"
	"time"

	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/internal/tick"
)

// A waiting writer tries the lock again after pollMin, then after twice as long each time
// up to pollMax, each wait cut or stretched by up to half at random. flock does not queue
// waiters, so a short first poll and a low cap keep a waiter from missing the gaps a busy
// holder leaves, and the random spread keeps two waiters from always trying together.
const (
	pollMin = time.Millisecond
	pollMax = 20 * time.Millisecond
)

// lockNote is how often a waiting writer says it is still waiting.
const lockNote = 5 * time.Minute

// ErrBusy is returned when another holder keeps the lock for the whole wait.
var ErrBusy = errors.New("another ahto process holds the lock")

// Lock takes an exclusive lock on f (tryLock: flock on unix, LockFileEx on Windows). It
// fails with ErrBusy at once when wait is 0, else after wait. Closing f releases it. A
// writer that waits says so in the log when it starts waiting and every lockNote after,
// naming the process that holds the lock (Holder).
func Lock(ctx context.Context, f *os.File, wait time.Duration) error {
	start := time.Now()
	deadline := start.Add(wait)
	var note time.Time
	poll := pollMin
	for {
		busy, err := tryLock(f)
		if err == nil {
			if !note.IsZero() {
				zerolog.Ctx(ctx).Info().Dur("waited", time.Since(start)).Msg("filelock: took the write lock")
			}
			return nil
		}
		if !busy {
			return err
		}
		if !time.Now().Before(deadline) {
			if pid := Holder(f); pid != "" {
				return fmt.Errorf("%w (pid %s holds it)", ErrBusy, pid)
			}
			return ErrBusy
		}
		if time.Since(note) >= lockNote {
			ev := zerolog.Ctx(ctx).Info().Str("holder_pid", Holder(f)).Dur("waited", time.Since(start).Round(time.Second))
			if note.IsZero() {
				ev.Dur("wait", wait).Msg("filelock: waiting for another ahto process to release the write lock")
			} else {
				ev.Msg("filelock: still waiting for the write lock")
			}
			note = time.Now()
		}
		pause := poll/2 + rand.N(poll) //nolint:gosec // jitter for a poll, not a secret
		if err := tick.Sleep(ctx, min(pause, time.Until(deadline))); err != nil {
			return err
		}
		poll = min(poll*2, pollMax)
	}
}

// MarkHolder writes this process's id into the lock file it holds, so a writer that has
// to wait can name it. A failure only loses that name.
func MarkHolder(f *os.File) {
	if f.Truncate(0) == nil {
		_, _ = f.WriteAt(strconv.AppendInt(nil, int64(os.Getpid()), 10), 0)
	}
}

// Holder is the process id that MarkHolder wrote, or "" when there is none.
func Holder(f *os.File) string {
	var b [20]byte
	n, _ := f.ReadAt(b[:], 0)
	if _, err := strconv.Atoi(string(b[:n])); err != nil {
		return ""
	}
	return string(b[:n])
}

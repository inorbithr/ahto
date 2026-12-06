package retry

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var errBusy = errors.New("busy")

func isBusy(err error) bool { return errors.Is(err, errBusy) }

func fast(attempts int, slept *int) Policy {
	return Policy{Attempts: attempts, Sleep: func(time.Duration) { *slept++ }}
}

func TestRenameBusyThenOK(t *testing.T) {
	calls, slept := 0, 0
	rename := func(a, b string) error {
		calls++
		if calls <= 2 {
			return errBusy
		}
		return nil
	}
	if err := renameWith(context.Background(), fast(5, &slept), rename, isBusy, "a", "b"); err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if calls != 3 || slept != 2 {
		t.Fatalf("calls = %d, pauses = %d, want 3 and 2", calls, slept)
	}
}

func TestRenameOtherErrorAtOnce(t *testing.T) {
	other := errors.New("other")
	calls, slept := 0, 0
	rename := func(a, b string) error { calls++; return other }
	if err := renameWith(context.Background(), fast(5, &slept), rename, isBusy, "a", "b"); !errors.Is(err, other) {
		t.Fatalf("err = %v, want %v", err, other)
	}
	if calls != 1 || slept != 0 {
		t.Fatalf("calls = %d, pauses = %d, want 1 and 0", calls, slept)
	}
}

func TestRenameStopsAtLimit(t *testing.T) {
	calls, slept := 0, 0
	rename := func(a, b string) error { calls++; return errBusy }
	if err := renameWith(context.Background(), fast(RenameAttempts, &slept), rename, isBusy, "a", "b"); !errors.Is(err, errBusy) {
		t.Fatalf("err = %v, want the busy error", err)
	}
	if calls != RenameAttempts || slept != RenameAttempts-1 {
		t.Fatalf("calls = %d, pauses = %d, want %d and %d", calls, slept, RenameAttempts, RenameAttempts-1)
	}
}

// A missing source is not a busy file: Rename returns fs.ErrNotExist after one try.
func TestRenameMissingSourceOnce(t *testing.T) {
	dir := t.TempDir()
	calls, slept := 0, 0
	rename := func(a, b string) error { calls++; return os.Rename(a, b) }
	err := renameWith(context.Background(), fast(RenameAttempts, &slept), rename, busy, filepath.Join(dir, "none"), filepath.Join(dir, "to"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("err = %v, want fs.ErrNotExist", err)
	}
	if calls != 1 || slept != 0 {
		t.Fatalf("calls = %d, pauses = %d, want 1 and 0", calls, slept)
	}
}

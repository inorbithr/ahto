package upgrade

import (
	"errors"
	"testing"
	"time"
)

var errBusy = errors.New("busy")

func isBusy(err error) bool { return errors.Is(err, errBusy) }

func TestRenameRetryBusyThenOK(t *testing.T) {
	calls := 0
	rename := func(a, b string) error {
		calls++
		if calls <= 2 {
			return errBusy
		}
		return nil
	}
	if err := renameRetry(rename, isBusy, time.Second, time.Millisecond, "a", "b"); err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if calls != 3 {
		t.Fatalf("rename called %d times, want 3", calls)
	}
}

func TestRenameRetryOtherErrorAtOnce(t *testing.T) {
	other := errors.New("other")
	calls := 0
	rename := func(a, b string) error { calls++; return other }
	if err := renameRetry(rename, isBusy, time.Second, time.Millisecond, "a", "b"); !errors.Is(err, other) {
		t.Fatalf("err = %v, want %v", err, other)
	}
	if calls != 1 {
		t.Fatalf("rename called %d times, want 1", calls)
	}
}

func TestRenameRetryStopsAtLimit(t *testing.T) {
	calls := 0
	rename := func(a, b string) error { calls++; return errBusy }
	start := time.Now()
	err := renameRetry(rename, isBusy, 30*time.Millisecond, time.Millisecond, "a", "b")
	if !errors.Is(err, errBusy) {
		t.Fatalf("err = %v, want the busy error", err)
	}
	if calls < 2 {
		t.Fatalf("rename called %d times, want a retry", calls)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("took %v, the limit was not respected", d)
	}
}

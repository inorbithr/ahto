package retry

import (
	"context"
	"os"
)

// RenameAttempts is the number of tries Rename makes: with the pauses of Policy the wait
// adds up to a few seconds (250 ms, 500 ms, 1 s and 2 s).
const RenameAttempts = 5

// Rename is os.Rename that, on Windows, tries again while another process holds a file for
// a moment (a virus scanner just after the file was written): a sharing violation, a lock
// violation or access denied. Any other error returns at once, and off Windows it is one
// plain rename.
func Rename(ctx context.Context, from, to string) error {
	return renameWith(ctx, Policy{Attempts: RenameAttempts}, os.Rename, busy, from, to)
}

func renameWith(ctx context.Context, p Policy, rename func(from, to string) error, retryable func(error) bool, from, to string) error {
	return p.Do(ctx, func() (bool, error) {
		err := rename(from, to)
		return err != nil && retryable(err), err
	})
}

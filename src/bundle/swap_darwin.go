//go:build darwin

package bundle

import "golang.org/x/sys/unix"

// exchangeDirs exchanges two directories in one step.
func exchangeDirs(a, b string) error {
	return unix.RenamexNp(a, b, unix.RENAME_SWAP)
}

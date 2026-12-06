//go:build windows

package upgrade

import (
	"errors"

	"golang.org/x/sys/windows"
)

// busy reports a sharing or lock violation, or access denied: another process has the
// file open for a moment.
func busy(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION) ||
		errors.Is(err, windows.ERROR_ACCESS_DENIED)
}

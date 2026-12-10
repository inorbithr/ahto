//go:build unix

package history

import (
	"syscall"
	"testing"
)

// scrubSelf is what Run calls first for a fix run. A test binary is never executed again.
var scrubSelf = func(ts []Task) error {
	if testing.Testing() {
		return nil
	}
	return scrubOwnEnv(ts, syscall.Exec)
}

//go:build !linux && !darwin

package bundle

import "errors"

// swapDirs is not available here; install moves the old directory aside instead.
func swapDirs(string, string) error { return errors.New("bundle: no atomic swap on this system") }

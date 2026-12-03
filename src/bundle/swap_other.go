//go:build !linux && !darwin

package bundle

import "errors"

// exchangeDirs is not available here; install moves the old directory aside instead.
func exchangeDirs(string, string) error { return errors.New("bundle: no atomic swap on this system") }

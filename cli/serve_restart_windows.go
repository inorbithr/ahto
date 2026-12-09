//go:build windows

package cli

import "errors"

// execSelf is not possible on Windows; restartBlocked says so before a restart begins.
func execSelf(string, []string, []string) error { return errors.New("not supported on windows") }

//go:build windows

package cli

import "errors"

// sendReload: Windows has no SIGHUP, so a test that reloads by signal cannot run there.
func sendReload() error { return errors.New("no SIGHUP on Windows") }

// sendReloadTo: the same for another process.
func sendReloadTo(int) error { return errors.New("no SIGHUP on Windows") }

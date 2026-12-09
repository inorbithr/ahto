//go:build !linux && !darwin

package history

import "os/exec"

// isolateNetwork has no way to take the network away on this platform.
func isolateNetwork(*exec.Cmd) error { return ErrNoNetworkIsolation }

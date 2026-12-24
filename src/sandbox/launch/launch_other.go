//go:build !linux && !darwin

package launch

import "errors"

// Run is built for Linux and macOS only: the other systems have no pty of this kind.
func Run(Options) (int, error) {
	return 0, errors.New("the sandbox launcher is not built for this system")
}

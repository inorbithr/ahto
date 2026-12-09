//go:build !unix

package runas

import "errors"

// CheckHome is not possible on this system.
func CheckHome(string, uint32) error {
	return errors.New("runas: running as another user needs a Unix system")
}

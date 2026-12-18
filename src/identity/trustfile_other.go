//go:build !unix

package identity

import "errors"

// ReadTrustFile refuses: the owner of a file cannot be checked here, so no trust root is read.
func ReadTrustFile(string) ([]byte, error) {
	return nil, errors.New("no owner check on this platform yet")
}

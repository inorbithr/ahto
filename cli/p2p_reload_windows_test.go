//go:build !unix

package cli

import "errors"

// sendHUP has no Windows form; TestP2PServeReloadsPeers skips first.
func sendHUP() error { return errors.ErrUnsupported }

//go:build !windows

package protocol

import (
	"errors"
	"syscall"
)

// addrInUse reports whether err is a refusal to listen because another program holds the address.
func addrInUse(err error) bool { return errors.Is(err, syscall.EADDRINUSE) }

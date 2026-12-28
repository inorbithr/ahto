package protocol

import (
	"errors"

	"golang.org/x/sys/windows"
)

// addrInUse reports whether err is a refusal to listen because another program holds the address:
// one that took it for itself alone answers with WSAEACCES.
func addrInUse(err error) bool {
	return errors.Is(err, windows.WSAEADDRINUSE) || errors.Is(err, windows.WSAEACCES)
}

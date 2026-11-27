// Command check is `ahto check` alone, for CI. It links the standard library and package
// check only, so CI builds it in seconds with no module download and no cgo, and decides
// from its plan whether Go's caches are needed at all (atlas/rfc/0015). `ahto check` in
// the ahto binary is the same code (cli/check.go).
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/inorbithr/ahto/src/check"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := check.Main(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

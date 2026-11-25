// Command ahto-engine is ahto: it hands the arguments to package cli. The `ahto` front
// binary (entrypoint/main.go) answers a cached `files` listing itself and runs this
// binary for everything else, with the same arguments (atlas/studies/0008).
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/0x19/ahto/cli"
	"github.com/0x19/ahto/src/lake"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := cli.Run(ctx, os.Args, version)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "ahto:", err)
		if errors.Is(err, lake.ErrLocked) {
			os.Exit(75) // EX_TEMPFAIL: another crawl holds the lake (atlas/rfc/0004, CLI)
		}
		os.Exit(1)
	}
}

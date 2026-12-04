//go:build ahto_light

// Command ahto, light build: no cgo and no DuckDB. It answers `query` and `serve` over an
// `ahto query-service` (package light; atlas/prd/0011, item 4).
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/inorbithr/ahto/src/light"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := light.Run(ctx, os.Args, version, os.Stdout, os.Stderr)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "ahto:", err)
		os.Exit(1)
	}
}

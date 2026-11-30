// Command bench runs ahto's benches. `bench history ...` is the History bench
// (atlas/rfc/0031, src/bench/history).
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/inorbithr/ahto/src/bench/history"
)

func main() {
	if len(os.Args) < 2 || os.Args[1] != "history" {
		_, _ = fmt.Fprint(os.Stderr, "usage: bench history <command>\n\n"+history.Usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := history.Main(ctx, os.Args[2:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

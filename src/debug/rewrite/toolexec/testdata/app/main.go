// Command app is the program the toolexec test builds with and without the wrapper. It
// starts the probe agent against AHTO_TEST_ENDPOINT, waits for the first poll, calls Work
// and sends what the probe saw.
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/inorbithr/ahto/sdk/go/probe"
)

func main() {
	ctx := context.Background()
	a, err := probe.Start(ctx, probe.Config{Service: "app", Version: "1", Endpoint: os.Getenv("AHTO_TEST_ENDPOINT"), Poll: 20 * time.Millisecond})
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	_ = a.Refresh(ctx)
	fmt.Println(Work(4))
	_ = a.Flush(ctx)
	_ = a.Close(ctx)
}

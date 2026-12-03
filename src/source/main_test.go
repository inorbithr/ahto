package source

import (
	"os"
	"runtime"
	"strconv"
	"testing"
	"time"
)

// The tests run client queries in query workers, as ahto does (isolate.go): the test
// program is the worker, so its main answers WorkerArg first.
func TestMain(m *testing.M) {
	// A worker started with LC_AHTO_TEST_HOG (a name the worker environment passes) holds
	// that many MiB of Go memory outside the engine, as a query result in Go would.
	if mib, err := strconv.Atoi(os.Getenv("LC_AHTO_TEST_HOG")); err == nil {
		go func() {
			hog := make([]byte, mib<<20)
			for i := 0; i < len(hog); i += 4096 {
				hog[i] = 1
			}
			time.Sleep(time.Hour)
			runtime.KeepAlive(hog)
		}()
	}
	if RunQueryWorker(os.Args) {
		return
	}
	if path := os.Getenv("AHTO_TEST_FAKE_PARENT"); path != "" {
		fakeParent(path)
	}
	os.Exit(m.Run())
}

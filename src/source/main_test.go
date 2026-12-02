package source

import (
	"os"
	"testing"
)

// The tests run client queries in query workers, as ahto does (isolate.go): the test
// program is the worker, so its main answers WorkerArg first.
func TestMain(m *testing.M) {
	if RunQueryWorker(os.Args) {
		return
	}
	if path := os.Getenv("AHTO_TEST_FAKE_PARENT"); path != "" {
		fakeParent(path)
	}
	os.Exit(m.Run())
}

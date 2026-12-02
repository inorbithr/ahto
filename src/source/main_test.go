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
	os.Exit(m.Run())
}

package testwait

import (
	"os"
	"os/exec"
	"runtime/debug"
	"testing"
)

// SmallStack runs the test t again in a process of its own, where a goroutine's stack may have
// at most most bytes, and answers true there: Go ends the whole process when a stack grows over
// its limit, and no recover stops that. In the first process it answers false once the other has
// ended, and t has failed when the other did.
func SmallStack(t *testing.T, most int) bool {
	t.Helper()
	const key = "AHTO_TEST_SMALL_STACK"
	if os.Getenv(key) == t.Name() {
		debug.SetMaxStack(most)
		return true
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$", "-test.parallel=3") //nolint:gosec // G204: this test program
	cmd.Env = append(os.Environ(), key+"="+t.Name())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, out[:min(len(out), 3000)])
	}
	return false
}

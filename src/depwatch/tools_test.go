package depwatch

import (
	"context"
	"strings"
	"testing"
)

// TestRunHidesSecrets starts a tool through the default runner: a secret of the
// process's environment must not reach it, a variable the caller adds must.
func TestRunHidesSecrets(t *testing.T) {
	t.Setenv("AHTO_TEST_API_TOKEN", "s3cret")
	out, err := run(context.Background(), []string{"AHTO_TEST_ADDED=1"}, "env")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "s3cret") {
		t.Errorf("the tool saw the secret:\n%s", out)
	}
	if !strings.Contains(string(out), "AHTO_TEST_ADDED=1") || !strings.Contains(string(out), "PATH=") {
		t.Errorf("the tool lost a variable:\n%s", out)
	}
}

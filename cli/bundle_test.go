package cli

import (
	"strings"
	"testing"
)

func TestCheckPublishEnvNamesOnly(t *testing.T) {
	for _, n := range []string{envPublishEndpoint, envPublishBucket, envPublishAccessKey, envPublishSecretKey, envPublishKeyFile} {
		t.Setenv(n, "")
	}
	t.Setenv(envPublishSecretKey, "s3cr3t-value")
	err := checkPublishEnv()
	if err == nil {
		t.Fatal("want an error for missing settings")
	}
	msg := err.Error()
	for _, n := range []string{envPublishEndpoint, envPublishBucket, envPublishAccessKey, envPublishKeyFile} {
		if !strings.Contains(msg, n) {
			t.Errorf("error lacks %s: %s", n, msg)
		}
	}
	if strings.Contains(msg, envPublishSecretKey) || strings.Contains(msg, "s3cr3t-value") {
		t.Errorf("error names a set variable or leaks a value: %s", msg)
	}
}

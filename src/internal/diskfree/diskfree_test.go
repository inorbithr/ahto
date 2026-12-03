package diskfree

import "testing"

func TestUsage(t *testing.T) {
	total, free, ok := Usage(t.TempDir())
	if !ok {
		t.Skip("this system does not report free space")
	}
	if total == 0 || free > total {
		t.Fatalf("total %d free %d", total, free)
	}
	if _, _, ok := Usage(t.TempDir() + "/missing"); ok {
		t.Error("a missing folder reported space")
	}
}

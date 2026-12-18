package sandbox

import "testing"

// The Seatbelt self-test runs /usr/bin/true under sandbox-exec with a minimal profile. A
// missing tool is a missing item, with the path in the reason.
func TestSeatbeltProbe(t *testing.T) {
	if i := seatbeltProbe("/nonexistent/sandbox-exec", "/usr/bin/true"); i.OK() || i.Name != ItemSeatbelt {
		t.Errorf("missing tool: %+v", i)
	}
	if i := seatbeltProbe(sandboxExec, "/nonexistent/prog"); i.OK() {
		t.Errorf("a program that cannot run passed the self-test: %+v", i)
	}
	i := seatbeltProbe(sandboxExec, "/usr/bin/true")
	t.Logf("seatbelt: %+v", i)
	if i.Reason == "" {
		t.Errorf("no reason: %+v", i)
	}
	if _, ok := (&Report{Items: hostItems()}).Item(ItemSeatbelt); !ok {
		t.Error("hostItems has no seatbelt item")
	}
}

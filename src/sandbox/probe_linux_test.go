package sandbox

import (
	"os"
	"path/filepath"
	"testing"
)

// cgroupProbe reads the process's own group from the "0::" line and the controllers there.
func TestCgroupProbeReadsOwnGroup(t *testing.T) {
	root := t.TempDir()
	own := filepath.Join(root, "user.slice")
	if err := os.MkdirAll(own, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(own, "cgroup.controllers"), []byte("cpu memory pids\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	self := filepath.Join(t.TempDir(), "cgroup")
	if err := os.WriteFile(self, []byte("0::/user.slice\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A temp dir is no cgroup2 mount, so the item says so, and says which group it looked at.
	it := cgroupProbe(root, self)
	if it.Name != ItemCgroup2 || it.OK() || it.Reason == "" {
		t.Errorf("item %+v", it)
	}
}

// The real probe on this Linux host: every Linux item is present with a status and a reason,
// and the user namespace attempt in a child ran (the host has `true`).
func TestHostItemsLinux(t *testing.T) {
	got := map[string]Item{}
	for _, i := range hostItems() {
		got[i.Name] = i
	}
	for _, n := range []string{ItemLandlock, ItemSeccomp, ItemUserNS, ItemCgroup2, ItemContainer} {
		if i, ok := got[n]; !ok || (i.Status != StatusOK && i.Status != StatusMissing) || i.Reason == "" {
			t.Errorf("%s: %+v", n, i)
		}
	}
	t.Logf("kernel %s", kernelName())
	for _, i := range got {
		t.Logf("%s %s %q %s", i.Name, i.Status, i.Value, i.Reason)
	}
}

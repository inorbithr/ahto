package firecracker

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/sandbox"
)

func pfWrite(t *testing.T, name, body string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	return p
}

// The KVM, CPU, cgroup and version checks say what to do for each way a host can fail.
func TestPreflightChecks(t *testing.T) {
	dir := t.TempDir()
	if f := checkKVM(filepath.Join(dir, "kvm")); !f.Problem || !strings.Contains(f.Message, "nested virtualization") {
		t.Errorf("missing /dev/kvm: %+v", f)
	}
	if f := checkKVM(pfWrite(t, "kvm", "", 0o600)); !f.Problem || !strings.Contains(f.Message, "not a character device") {
		t.Errorf("regular file as /dev/kvm: %+v", f)
	}

	flags := pfWrite(t, "cpuinfo", "processor : 0\nflags : fpu vme vmx sse\n", 0o600)
	if f := checkCPU(flags, "amd64"); f.Problem {
		t.Errorf("vmx: %+v", f)
	}
	none := pfWrite(t, "cpuinfo", "flags : fpu vme sse\n", 0o600)
	if f := checkCPU(none, "amd64"); !f.Problem || !strings.Contains(f.Message, "nested") {
		t.Errorf("no flag: %+v", f)
	}
	if f := checkCPU(none, "arm64"); f.Problem {
		t.Errorf("arm64 has no flag to check: %+v", f)
	}

	cg := t.TempDir()
	if f := checkCgroups(cg); !f.Problem || !strings.Contains(f.Message, "cgroup v2 is not mounted") {
		t.Errorf("no cgroup v2: %+v", f)
	}
	if err := os.WriteFile(filepath.Join(cg, "cgroup.controllers"), []byte("cpu memory\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if f := checkCgroups(cg); !f.Problem || !strings.Contains(f.Message, "pids") {
		t.Errorf("pids missing: %+v", f)
	}
	if err := os.WriteFile(filepath.Join(cg, "cgroup.controllers"), []byte("cpuset cpu io memory pids\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if f := checkCgroups(cg); f.Problem {
		t.Errorf("all controllers: %+v", f)
	}
}

func TestPreflightVersions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	script := func(name, line string) string {
		return pfWrite(t, name, "#!/bin/sh\necho '"+line+"'\necho\necho 'exported'\n", 0o700)
	}
	for _, c := range []struct {
		jailer, fc string
		problem    string
	}{
		{"Jailer v1.18.0", "Firecracker v1.18.0", ""},
		{"Jailer v1.18.0", "Firecracker v1.17.1", "different releases"},
		{"Jailer v1.16.0", "Firecracker v1.16.0", "older than the minimum"},
		{"Jailer", "Firecracker v1.18.0", "no version"},
	} {
		f := checkVersions(script("jailer", c.jailer), script("firecracker", c.fc))
		if c.problem == "" && f.Problem || c.problem != "" && (!f.Problem || !strings.Contains(f.Message, c.problem)) {
			t.Errorf("%q and %q: %+v", c.jailer, c.fc, f)
		}
	}
}

// Off Linux Preflight reports the sandbox as not available and no problem; on Linux it
// names the same checks, whatever the host has.
func TestPreflight(t *testing.T) {
	fs := Preflight(Config{})
	if runtime.GOOS != "linux" {
		if len(fs) != 1 || fs[0].Problem || !strings.Contains(fs[0].Message, "not available on "+runtime.GOOS) {
			t.Errorf("Preflight off Linux = %+v", fs)
		}
		if PreflightError(fs) != nil {
			t.Error("not available is not an error")
		}
		return
	}
	names := map[string]bool{}
	for _, f := range fs {
		names[f.Name] = true
	}
	for _, n := range []string{"sandbox kvm", "sandbox cpu", "sandbox cgroup", "sandbox uids"} {
		if !names[n] {
			t.Errorf("no %s check in %+v", n, fs)
		}
	}
}

// Availability is missing, with the reason, on a host that cannot run Firecracker or when no
// binary is named, and never invents a pass.
func TestAvailabilityNamesTheMissing(t *testing.T) {
	it := Availability(Config{})
	if it.Name != sandbox.ItemFirecracker || it.OK() || it.Reason == "" {
		t.Errorf("empty config: %+v", it)
	}
	if runtime.GOOS == "linux" && !strings.Contains(it.Reason, "names no binary") {
		t.Errorf("reason %q", it.Reason)
	}
}

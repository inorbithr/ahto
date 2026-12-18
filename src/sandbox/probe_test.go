package sandbox

import (
	"os"
	"strings"
	"syscall"
	"testing"
)

// Each classifier turns one syscall result or file into an item with a reason.
func TestProbeClassifiers(t *testing.T) {
	for _, c := range []struct {
		name       string
		got        Item
		status     string
		value, why string
	}{
		{"landlock abi", landlockItem(4, nil), StatusOK, "abi 4", "ABI 4"},
		{"landlock abi 0", landlockItem(0, nil), StatusMissing, "", "ABI 0"},
		{"landlock no syscall", landlockItem(0, syscall.ENOSYS), StatusMissing, "", "5.13"},
		{"landlock disabled at boot", landlockItem(0, syscall.EOPNOTSUPP), StatusMissing, "", "lsm="},
		{"landlock blocked by seccomp", landlockItem(0, syscall.EPERM), StatusMissing, "", "seccomp profile"},
		{"seccomp filter", seccompItem(syscall.EFAULT, "0"), StatusOK, "filter", "available"},
		{"seccomp under a filter", seccompItem(syscall.EFAULT, " 2"), StatusOK, "filter", "already runs under a filter"},
		{"seccomp none", seccompItem(syscall.EINVAL, "0"), StatusMissing, "", "CONFIG_SECCOMP_FILTER"},
		{"userns cloned", userNSItem("", "", "", true, nil), StatusOK, "clone ok", "new user namespace"},
		{"userns blocked in a container", userNSItem("", "", "", true, syscall.EPERM), StatusMissing, "", "seccomp profile"},
		{"userns apparmor", userNSItem("", "", "1", true, syscall.EPERM), StatusMissing, "", "apparmor_restrict_unprivileged_userns is 1"},
		{"userns no child, sysctl off", userNSItem("0", "", "", false, nil), StatusMissing, "", "unprivileged_userns_clone is 0"},
		{"userns no child, none allowed", userNSItem("", "0", "", false, nil), StatusMissing, "", "max_user_namespaces is 0"},
		{"userns no child, sysctls fine", userNSItem("1\n", "63000\n", "0", false, nil), StatusOK, "sysctl", "not tried"},
		{"cgroup delegated", cgroupItem(true, "/sys/fs/cgroup", "/sys/fs/cgroup/user.slice", []string{"cpu", "memory", "pids"}, true), StatusOK, "controllers cpu,memory,pids", "below"},
		{"cgroup read only", cgroupItem(true, "/sys/fs/cgroup", "/sys/fs/cgroup", nil, false), StatusMissing, "", "no delegation"},
		{"cgroup v1", cgroupItem(false, "/sys/fs/cgroup", "/sys/fs/cgroup", nil, false), StatusMissing, "", "not mounted"},
		{"container", containerItem("docker"), StatusOK, "docker", "inside docker"},
		{"no container", containerItem(""), StatusMissing, "", "not inside"},
	} {
		if c.got.Status != c.status || c.got.Value != c.value || !strings.Contains(c.got.Reason, c.why) {
			t.Errorf("%s: %+v, want status %s value %q reason containing %q", c.name, c.got, c.status, c.value, c.why)
		}
		if c.got.Name == "" || c.got.Reason == "" {
			t.Errorf("%s: an item names itself and says why: %+v", c.name, c.got)
		}
	}
}

// Probe runs the host probe once and answers the same report afterwards; the Firecracker
// item the caller names is in it.
func TestProbeIsCached(t *testing.T) {
	probeMu.Lock()
	probed = nil
	probeMu.Unlock()
	t.Cleanup(func() { probeMu.Lock(); probed = nil; probeMu.Unlock() })
	calls := 0
	o := Options{Firecracker: func() Item { calls++; return missing(ItemFirecracker, "no kvm") }}
	a, b := Probe(o), Probe(o)
	if a != b || calls != 1 {
		t.Fatalf("probe ran %d times, reports %p %p", calls, a, b)
	}
	if it, ok := a.Item(ItemFirecracker); !ok || it.OK() {
		t.Errorf("firecracker item %+v", it)
	}
	if a.OS == "" || a.Arch == "" || a.ProbedAt.IsZero() {
		t.Errorf("report %+v", a)
	}
	for _, i := range a.Items {
		if i.Status != StatusOK && i.Status != StatusMissing {
			t.Errorf("item %+v has a status that is neither ok nor missing", i)
		}
	}
	if !strings.Contains(a.String(), ItemFirecracker) {
		t.Errorf("text: %s", a.String())
	}
}

func BenchmarkProbeCached(b *testing.B) {
	Probe(Options{})
	b.ReportAllocs()
	for b.Loop() {
		Probe(Options{})
	}
}

// A probe child starts from an absolute path with an empty environment, whatever the
// gateway's own environment holds.
func TestProbeCommandHasEmptyEnv(t *testing.T) {
	t.Setenv("AHTO_SECRET_FOR_TEST", "x")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd, ok := probeCommand(t.Context(), []string{"/nonexistent/first", exe, "/nonexistent/last"}, "-x")
	if !ok || cmd.Path != exe || cmd.Env == nil || len(cmd.Env) != 0 {
		t.Fatalf("command %+v ok=%v: want the first existing path and a non-nil empty env", cmd, ok)
	}
	if _, ok := probeCommand(t.Context(), []string{"/nonexistent/a", "/nonexistent/b"}); ok {
		t.Error("a command was made from paths that do not exist")
	}
}

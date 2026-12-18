package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// What an Item says. The probe only reports; nothing here turns a sandbox on (RFC 0061,
// phase 0).
const (
	StatusOK      = "ok"
	StatusMissing = "missing"
)

// The names of the items a Report can hold. An item is left out on an OS it does not apply
// to, except Firecracker, which every report names.
const (
	ItemLandlock    = "landlock"    // Linux: landlock_create_ruleset, the file system layer
	ItemSeccomp     = "seccomp"     // Linux: seccomp filter mode
	ItemUserNS      = "userns"      // Linux: unprivileged user namespaces
	ItemCgroup2     = "cgroup2"     // Linux: a cgroup v2 group this process may delegate from
	ItemContainer   = "container"   // Linux: ok when running inside a container
	ItemSeatbelt    = "seatbelt"    // macOS: sandbox-exec and a profile that runs
	ItemFirecracker = "firecracker" // the existing provider: /dev/kvm and its binaries
)

// Item is one probed fact. Status is StatusOK or StatusMissing, Reason says why in a
// sentence, and Value is the short fact behind it ("abi 4", "cgroup v2 at /sys/fs/cgroup").
// For ItemContainer, ok means "inside a container" (a fact the caller reads, not a defect).
type Item struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Value  string `json:"value,omitempty"`
	Reason string `json:"reason"`
}

// OK reports whether the item is StatusOK.
func (i Item) OK() bool { return i.Status == StatusOK }

func ok(name, value, reason string) Item {
	return Item{Name: name, Status: StatusOK, Value: value, Reason: reason}
}
func missing(name, reason string) Item {
	return Item{Name: name, Status: StatusMissing, Reason: reason}
}

// Report is what the host offers, probed once. It changes no behaviour: no run uses it yet.
type Report struct {
	OS   string `json:"os"`
	Arch string `json:"arch"`
	// Kernel is the kernel's name and release, "Linux 6.8.0-1" or "Darwin 25.1.0".
	Kernel string `json:"kernel"`
	// ProbedAt is when the probe ran.
	ProbedAt time.Time `json:"probed_at"`
	Items    []Item    `json:"items"`
}

// Item returns the item named name.
func (r *Report) Item(name string) (Item, bool) {
	for _, i := range r.Items {
		if i.Name == name {
			return i, true
		}
	}
	return Item{}, false
}

// Options is what a probe takes from the process around it: the provider checks that live
// in other packages. A nil field leaves its item out.
type Options struct {
	// Firecracker checks the existing Firecracker provider (firecracker.Availability, with the
	// configured binaries); sandbox cannot import it.
	Firecracker func() Item
}

var (
	probeMu sync.Mutex
	probed  *Report
)

// Probe returns the host's report, running the probe on the first call and answering the
// cached report on every later call (it never changes while the process runs). o is read
// only by the first call. A call after the first costs one lock and no allocation.
func Probe(o Options) *Report {
	probeMu.Lock()
	defer probeMu.Unlock()
	if probed == nil {
		probed = Run(o)
	}
	return probed
}

// Run probes the host now, without the cache.
func Run(o Options) *Report {
	r := &Report{OS: runtime.GOOS, Arch: runtime.GOARCH, ProbedAt: time.Now().UTC()}
	r.Kernel = kernelName()
	r.Items = hostItems()
	if o.Firecracker != nil {
		r.Items = append(r.Items, o.Firecracker())
	}
	return r
}

// The classifiers below turn what a syscall or a file said into an Item. They take plain
// values so a test needs neither the syscall nor the OS.

// landlockItem is the item for the result of landlock_create_ruleset with
// LANDLOCK_CREATE_RULESET_VERSION: the ABI (> 0) or the error.
func landlockItem(abi int, err error) Item {
	switch {
	case err == nil && abi > 0:
		return ok(ItemLandlock, "abi "+strconv.Itoa(abi), "landlock_create_ruleset reports ABI "+strconv.Itoa(abi))
	case err == nil:
		return missing(ItemLandlock, "landlock_create_ruleset reported ABI 0")
	case errors.Is(err, syscall.ENOSYS):
		return missing(ItemLandlock, "the kernel has no Landlock syscalls (needs Linux 5.13 or newer built with CONFIG_SECURITY_LANDLOCK)")
	case errors.Is(err, syscall.EOPNOTSUPP):
		return missing(ItemLandlock, "Landlock is built in but not enabled (add landlock to the lsm= boot parameter)")
	case errors.Is(err, syscall.EPERM):
		return missing(ItemLandlock, "the syscall is refused (a seccomp profile, such as a container runtime's, blocks landlock_create_ruleset)")
	}
	return missing(ItemLandlock, "landlock_create_ruleset: "+err.Error())
}

// seccompItem is the item for prctl(PR_SET_SECCOMP, SECCOMP_MODE_FILTER, NULL): EFAULT says
// the filter mode exists (the NULL program is the fault), EINVAL that it does not. mode is
// the "Seccomp:" line of /proc/self/status, "" when unread.
func seccompItem(err error, mode string) Item {
	by := ""
	switch strings.TrimSpace(mode) {
	case "2":
		by = "; this process already runs under a filter (a container runtime's, or systemd's)"
	}
	switch {
	case errors.Is(err, syscall.EFAULT):
		return ok(ItemSeccomp, "filter", "seccomp filter mode is available"+by)
	case errors.Is(err, syscall.EINVAL), errors.Is(err, syscall.ENOSYS):
		return missing(ItemSeccomp, "the kernel has no seccomp filter mode (CONFIG_SECCOMP_FILTER)")
	case err == nil:
		return missing(ItemSeccomp, "prctl(PR_SET_SECCOMP) accepted a null filter, which a kernel does not do")
	}
	return missing(ItemSeccomp, "prctl(PR_SET_SECCOMP): "+err.Error())
}

// userNSItem is the item for unprivileged user namespaces. unpriv is the content of
// /proc/sys/kernel/unprivileged_userns_clone and maxNS of /proc/sys/user/max_user_namespaces
// ("" when the file is absent, which mainline kernels leave out for unpriv), apparmor that of
// /proc/sys/kernel/apparmor_restrict_unprivileged_userns, and tried the result of cloning
// into a new user namespace in a child (nil is success; a nil tried with tryRan false means
// the child could not be run and only the sysctls speak).
func userNSItem(unpriv, maxNS, apparmor string, tryRan bool, tried error) Item {
	unpriv, maxNS, apparmor = strings.TrimSpace(unpriv), strings.TrimSpace(maxNS), strings.TrimSpace(apparmor)
	switch {
	case tryRan && tried == nil:
		return ok(ItemUserNS, "clone ok", "a child entered a new user namespace without privilege")
	case tryRan && errors.Is(tried, syscall.EPERM):
		why := "clone(CLONE_NEWUSER) is refused (a seccomp profile, such as a container runtime's, or a security module blocks it)"
		if apparmor == "1" {
			why += "; kernel.apparmor_restrict_unprivileged_userns is 1 on this host (an AppArmor profile must allow the program)"
		}
		return missing(ItemUserNS, why)
	case tryRan:
		return missing(ItemUserNS, "clone(CLONE_NEWUSER): "+tried.Error())
	case unpriv == "0":
		return missing(ItemUserNS, "kernel.unprivileged_userns_clone is 0")
	case maxNS == "0":
		return missing(ItemUserNS, "user.max_user_namespaces is 0")
	case apparmor == "1":
		return missing(ItemUserNS, "apparmor_restrict_unprivileged_userns is 1")
	}
	return ok(ItemUserNS, "sysctl", "no sysctl forbids it (the clone was not tried)")
}

// cgroupItem is the item for cgroup v2 delegation: mounted says the unified hierarchy is
// mounted at root, own is this process's group directory below it, controllers the
// controllers that group has, and writable whether the process may create a child group
// there (the delegation).
func cgroupItem(mounted bool, root, own string, controllers []string, writable bool) Item {
	switch {
	case !mounted:
		return missing(ItemCgroup2, "cgroup v2 is not mounted at "+root+" (the host runs cgroup v1 or the unified hierarchy is elsewhere)")
	case !writable:
		return missing(ItemCgroup2, own+" is not writable by this user: no delegation (systemd Delegate=yes, or run as root)")
	}
	return ok(ItemCgroup2, "controllers "+strings.Join(controllers, ","), "this process may make groups below "+own)
}

// containerItem is the item for the container markers: kind from container.Kind.
func containerItem(kind string) Item {
	if kind == "" {
		return missing(ItemContainer, "not inside a container")
	}
	return ok(ItemContainer, kind, "running inside "+kind+": user namespaces are usually blocked, Landlock and seccomp are the layers there")
}

// String is the report as text, one line for the kernel then one per item.
func (r *Report) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s/%s kernel %s\n", r.OS, r.Arch, r.Kernel)
	for _, i := range r.Items {
		fmt.Fprintf(&b, "%-12s %-8s %s\n", i.Name, i.Status, i.Reason)
	}
	return b.String()
}

// probeCommand is the one way a probe starts a child: the first of paths (all absolute) that
// exists, run with an empty environment, so the gateway's variables (tokens, keys) never reach
// a probe child and PATH decides nothing. ok is false when none exists.
func probeCommand(ctx context.Context, paths []string, args ...string) (cmd *exec.Cmd, ok bool) {
	for _, p := range paths {
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			cmd = exec.CommandContext(ctx, p, args...) //nolint:gosec // p is one of the absolute constants the caller names
			cmd.Env = []string{}
			return cmd, true
		}
	}
	return nil, false
}

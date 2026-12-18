package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/inorbithr/ahto/src/internal/container"
)

// The Linux probe reads what a sandbox needs from the kernel. Each probe is a small function
// over a path or a syscall so that a test can feed it a made-up host.

const (
	prSetSeccomp        = 22 // PR_SET_SECCOMP
	seccompModeFilter   = 2  // SECCOMP_MODE_FILTER
	landlockVersionFlag = 1  // LANDLOCK_CREATE_RULESET_VERSION
	cgroupRoot          = "/sys/fs/cgroup"
)

func hostItems() []Item {
	return []Item{
		landlockProbe(), seccompProbe(), userNSProbe(),
		cgroupProbe(cgroupRoot, "/proc/self/cgroup"), containerItem(container.Kind()),
	}
}

// landlockProbe asks the kernel for its Landlock ABI: landlock_create_ruleset(NULL, 0,
// LANDLOCK_CREATE_RULESET_VERSION) creates nothing and returns the version.
func landlockProbe() Item {
	abi, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, landlockVersionFlag)
	if errno != 0 {
		return landlockItem(0, errno)
	}
	return landlockItem(int(abi), nil) //nolint:gosec // G115: a small ABI number
}

// seccompProbe calls prctl(PR_SET_SECCOMP, SECCOMP_MODE_FILTER, NULL): no filter is
// installed (the program is null), and the error says whether the mode exists.
func seccompProbe() Item {
	_, _, errno := unix.Syscall(unix.SYS_PRCTL, prSetSeccomp, seccompModeFilter, 0)
	mode := ""
	if b, err := os.ReadFile("/proc/self/status"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(l, "Seccomp:"); ok {
				mode = v
			}
		}
	}
	if errno == 0 {
		return seccompItem(nil, mode)
	}
	return seccompItem(errno, mode)
}

// userNSProbe tries what the namespace provider will do: a child in a new user namespace.
// The sysctls explain a refusal; they are read in any case.
func userNSProbe() Item {
	read := func(p string) string { b, _ := os.ReadFile(p); return string(b) }
	unpriv := read("/proc/sys/kernel/unprivileged_userns_clone")
	maxNS := read("/proc/sys/user/max_user_namespaces")
	apparmor := read("/proc/sys/kernel/apparmor_restrict_unprivileged_userns")
	ran, err := tryUserNS()
	return userNSItem(unpriv, maxNS, apparmor, ran, err)
}

// trueBinaries are where `true` lives, by absolute path (a PATH lookup would let the
// environment choose the program).
var trueBinaries = []string{"/bin/true", "/usr/bin/true"}

// tryUserNS runs `true` in a new user namespace, with an empty environment. ran is false
// when neither /bin/true nor /usr/bin/true exists.
func tryUserNS() (ran bool, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd, ok := probeCommand(ctx, trueBinaries)
	if !ok {
		return false, nil
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWUSER}
	return true, cmd.Run()
}

// cgroupProbe checks cgroup v2 delegation: the unified hierarchy at root, this process's own
// group (the "0::" line of selfCgroup) and whether the process may write there.
func cgroupProbe(root, selfCgroup string) Item {
	var st unix.Statfs_t
	mounted := unix.Statfs(root, &st) == nil && st.Type == unix.CGROUP2_SUPER_MAGIC
	own := root
	if b, err := os.ReadFile(selfCgroup); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if p, ok := strings.CutPrefix(l, "0::"); ok {
				own = filepath.Join(root, filepath.Clean("/"+p))
			}
		}
	}
	var controllers []string
	if b, err := os.ReadFile(filepath.Join(own, "cgroup.controllers")); err == nil { //nolint:gosec // own is Clean("/"+path) joined below the cgroup root: it cannot leave it, and the file is read only
		controllers = strings.Fields(string(b))
	}
	writable := unix.Access(own, unix.W_OK) == nil
	return cgroupItem(mounted, root, own, controllers, writable)
}

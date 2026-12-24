package firecracker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/inorbithr/ahto/src/internal/childenv"
	"github.com/inorbithr/ahto/src/sandbox"
)

// Finding is one result of Preflight: what was checked and what to do when it failed.
// The checks live here, next to the provider that needs them, and `ahto doctor` and
// `ahto sandbox host` both run them (atlas/rfc/0028).
type Finding struct {
	Name    string `json:"name"`
	Problem bool   `json:"problem"`
	Message string `json:"message"`
}

// Where the host's facts are read from; the checks take them as arguments so that tests
// can point them at files they made.
const (
	kvmDevice    = "/dev/kvm"
	cpuInfoFile  = "/proc/cpuinfo"
	defaultCgDir = "/sys/fs/cgroup"
)

// Preflight checks what a Firecracker sandbox needs from the host, before the first
// microVM boots: KVM, the CPU's virtualization flag, cgroup v2, and, for each path c
// names, the version of the binaries and the trust rules the provider applies later.
// Off Linux it returns one finding that says so, which is no problem.
func Preflight(c Config) []Finding {
	if runtime.GOOS != "linux" {
		return []Finding{{Name: "sandbox", Message: "not available on " + runtime.GOOS + " (Firecracker runs on Linux with KVM only)"}}
	}
	fs := []Finding{checkKVM(kvmDevice), checkCPU(cpuInfoFile, runtime.GOARCH), checkCgroups(cgroupRootDir())}
	return append(fs, checkConfig(c)...)
}

// PreflightError joins the findings that are problems, or returns nil.
func PreflightError(fs []Finding) error {
	var errs []error
	for _, f := range fs {
		if f.Problem {
			errs = append(errs, fmt.Errorf("%s: %s", f.Name, f.Message))
		}
	}
	return errors.Join(errs...)
}

func checkKVM(dev string) Finding {
	f := Finding{Name: "sandbox kvm"}
	st, err := os.Stat(dev)
	switch {
	case errors.Is(err, os.ErrNotExist):
		f.Problem, f.Message = true, dev+" is missing: load kvm_intel or kvm_amd (modprobe); in a virtual machine turn on "+
			"nested virtualization at the hypervisor (many cloud instance types do not offer it); in a container or pod pass the device in"
		return f
	case err != nil:
		f.Problem, f.Message = true, err.Error()
		return f
	case st.Mode()&os.ModeCharDevice == 0:
		f.Problem, f.Message = true, dev+" is not a character device"
		return f
	}
	file, err := os.OpenFile(dev, os.O_RDWR, 0)
	switch {
	case err == nil:
		_ = file.Close()
		f.Message = dev + " is usable"
	case errors.Is(err, syscall.EACCES) && os.Geteuid() != 0:
		f.Message = dev + " is not open to this user; the sandbox host runs as root and can open it"
	default:
		f.Problem, f.Message = true, "cannot open "+dev+" read-write: "+err.Error()+" (join the kvm group, or run as root)"
	}
	return f
}

func checkCPU(cpuinfo, arch string) Finding {
	f := Finding{Name: "sandbox cpu"}
	if arch != "amd64" {
		f.Message = "no virtualization flag to check on " + arch
		return f
	}
	b, err := os.ReadFile(cpuinfo)
	if err != nil {
		f.Problem, f.Message = true, err.Error()
		return f
	}
	for _, line := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(line, "flags") {
			continue
		}
		for _, w := range strings.Fields(line) {
			if w == "vmx" || w == "svm" {
				f.Message = "the CPU has " + w
				return f
			}
		}
	}
	f.Problem, f.Message = true, "no vmx or svm flag in "+cpuinfo+": the CPU has no hardware virtualization, or the hypervisor hides it (turn on nested virtualization)"
	return f
}

// checkCgroups wants cgroup v2 at root with the cpu, memory and pids controllers: the
// jailer runs with --cgroup-version 2.
func checkCgroups(root string) Finding {
	f := Finding{Name: "sandbox cgroup"}
	b, err := os.ReadFile(root + "/cgroup.controllers")
	if err != nil {
		f.Problem, f.Message = true, "cgroup v2 is not mounted at "+root+" (the jailer runs with --cgroup-version 2): boot with systemd.unified_cgroup_hierarchy=1"
		return f
	}
	have := strings.Fields(string(b))
	var missing []string
	for _, want := range []string{"cpu", "memory", "pids"} {
		found := false
		for _, h := range have {
			found = found || h == want
		}
		if !found {
			missing = append(missing, want)
		}
	}
	if len(missing) > 0 {
		f.Problem, f.Message = true, "cgroup v2 at "+root+" lacks the "+strings.Join(missing, ", ")+" controller (enable it in the parent's cgroup.subtree_control)"
		return f
	}
	f.Message = "cgroup v2 with cpu, memory and pids"
	return f
}

var versionRE = regexp.MustCompile(`v?(\d+\.\d+\.\d+)`)

// binaryVersion runs `<path> --version` and returns the version in its first line.
func binaryVersion(path string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version") //nolint:gosec // the caller named this binary and passed the trust check
	cmd.Env = childenv.Strip(os.Environ())
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	line, _, _ := strings.Cut(string(out), "\n")
	m := versionRE.FindStringSubmatch(line)
	if m == nil {
		return "", fmt.Errorf("no version in %q", line)
	}
	return m[1], nil
}

// checkVersions wants firecracker and the jailer at MinVersion or newer, from one release.
func checkVersions(jailer, fc string) Finding {
	f := Finding{Name: "sandbox firecracker"}
	jv, err := binaryVersion(jailer)
	if err != nil {
		f.Problem, f.Message = true, "jailer --version: "+err.Error()
		return f
	}
	fv, err := binaryVersion(fc)
	if err != nil {
		f.Problem, f.Message = true, "firecracker --version: "+err.Error()
		return f
	}
	if err := checkVersion(fv); err != nil {
		f.Problem, f.Message = true, err.Error()+"; install a newer release (mise run sandbox:image downloads one)"
		return f
	}
	if jv != fv {
		f.Problem, f.Message = true, fmt.Sprintf("jailer %s and firecracker %s are from different releases; install both from one", jv, fv)
		return f
	}
	f.Message = "firecracker and jailer " + fv
	return f
}

// Availability is Preflight as one sandbox.Item for the host's probe (src/sandbox, RFC
// 0061): ok when every check passes, and missing, with the failed checks' messages, when
// one does not or when c names no Firecracker binary at all. It adds no check of its own.
func Availability(c Config) sandbox.Item {
	if runtime.GOOS != "linux" {
		return sandbox.Item{Name: sandbox.ItemFirecracker, Status: sandbox.StatusMissing, Reason: "Firecracker runs on Linux with KVM only"}
	}
	var problems []string
	if c.Firecracker == "" && c.Jailer == "" && c.HostSocket == "" {
		problems = append(problems, "agents.dispatch.firecracker names no binary")
	}
	for _, f := range Preflight(c) {
		if f.Problem {
			problems = append(problems, f.Name+": "+f.Message)
		}
	}
	if len(problems) > 0 {
		return sandbox.Item{Name: sandbox.ItemFirecracker, Status: sandbox.StatusMissing, Reason: strings.Join(problems, "; ")}
	}
	return sandbox.Item{Name: sandbox.ItemFirecracker, Status: sandbox.StatusOK, Value: "kvm", Reason: "every Firecracker preflight check passes"}
}

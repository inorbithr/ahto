// Package sandbox is the one interface ahto uses to run a command in an isolated
// machine: a Provider creates a Sandbox, the Sandbox runs commands, takes files in and
// gives files out, and is stopped and destroyed. A provider says what it isolates with
// through Capabilities, so a caller can refuse one that is too weak for the work.
//
// src/sandbox/firecracker is the first provider: a Firecracker microVM under the
// jailer, with no network device; the guest reaches the outside only through a vsock
// forwarder to an egress gate on the host (atlas/rfc/0028).
package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/internal/words"
)

// GuestUser is the uid and gid of the unprivileged user every sandbox image has, and
// GuestHome is its home (scripts/sandbox-image.sh). The work disk's root belongs to it.
const (
	GuestUser = 1000
	GuestHome = "/home/ahto"
)

// Provider creates sandboxes of one kind.
type Provider interface {
	// Name is the provider's short name, such as "firecracker".
	Name() string
	// Capabilities says what the sandboxes of this provider isolate with and allow.
	Capabilities() Capabilities
	// Create starts a sandbox and returns once it answers commands. On error nothing is
	// left behind.
	Create(ctx context.Context, spec Spec) (Sandbox, error)
}

// Sandbox is one running isolated machine. Its methods may be called from several
// goroutines; Exec calls may run at the same time.
type Sandbox interface {
	// ID is the sandbox's id, unique among the provider's live sandboxes.
	ID() string
	// Exec runs req and calls emit for each event, in order, from one goroutine. It
	// returns the command's exit code once the command ended and every event was
	// emitted. A command that could not start returns an error and no code. When the
	// command ends, times out or ctx ends, every process it started is killed.
	Exec(ctx context.Context, req ExecRequest, emit func(Event)) (code int, err error)
	// CopyIn writes data to path in the sandbox with mode, replacing a file there.
	CopyIn(ctx context.Context, path string, data []byte, mode fs.FileMode) error
	// CopyOut reads the file at path in the sandbox.
	CopyOut(ctx context.Context, path string) ([]byte, error)
	// Stop asks the machine to shut down and waits until it is down or ctx ends; then
	// the machine is killed. A stopped sandbox answers nothing more.
	Stop(ctx context.Context) error
	// Destroy kills what is left of the sandbox and removes everything it left on the
	// host. It may be called more than once and after a failed Stop.
	Destroy(ctx context.Context) error
}

// Capabilities says what a provider's sandboxes isolate with and allow.
type Capabilities struct {
	// Isolation names the boundary: "microvm" for a hardware-virtualized guest.
	Isolation string
	// Network names the way out: "none" or "egress-gate" (only through an allow list on
	// the host).
	Network string
	// MaxMemMiB, MaxVCPU and MaxWorkMiB are the largest Spec the provider accepts.
	MaxMemMiB, MaxVCPU, MaxWorkMiB int
	// MaxCopy is the largest file CopyIn or CopyOut moves, in bytes.
	MaxCopy int64
	// Snapshot is true when sandboxes can be snapshotted and restored.
	Snapshot bool
}

// Spec is what Create builds.
type Spec struct {
	// ID names the sandbox. It must be 1 to 60 letters, digits and dashes. Empty means
	// the provider picks one.
	ID string
	// MemMiB is the guest memory. VCPU is the number of virtual CPUs. WorkMiB is the
	// size of the writable /work disk. Zero means the provider's default.
	MemMiB, VCPU, WorkMiB int
	// Egress, when set, lets the guest reach the listed hosts through a gate on the host.
	// Nil means the guest reaches nothing at all.
	Egress *Egress
}

// Egress is the allow list of the gate a sandbox's traffic leaves through.
type Egress struct {
	// Hosts are exact names or "*.suffix" patterns (see src/egress Gate.Hosts). It may
	// be empty when Route is set: the guest then reaches only the route.
	Hosts []string
	// Ports are the ports a tunnel may go to. Empty means 443 only.
	Ports []uint16
	// Report, when set, hears every CONNECT the gate decided: the host and port asked
	// for, and whether it was let through. It must not block.
	Report func(host string, port uint16, allowed bool)
	// Route, when set, serves the plain HTTP requests the guest sends to the gate's own
	// address (wire.ProxyAddr in the guest), on the host. An egress.Handler there adds a
	// credential the guest never holds (see src/egress Gate.Route).
	Route http.Handler
}

// ExecRequest is one command to run.
type ExecRequest struct {
	// Argv is the program and its arguments. Argv[0] is looked up in the PATH of Env
	// when it has no slash.
	Argv []string
	// Env is the command's whole environment, NAME=value pairs. Nothing is inherited
	// from the sandbox's init or from ahto: a variable the command needs must be here.
	// Use Env to build it from an allow list. A provider may add its own variables (the
	// egress proxy) and these replace any of the same name.
	Env []string
	// Dir is the working directory, an absolute path. Empty means /work.
	Dir string
	// UID and GID are the user the command runs as. Zero runs it as root in the guest.
	UID, GID uint32
	// Timeout ends the command, and every process it started, after this long. Zero
	// means no limit beyond ctx.
	Timeout time.Duration
}

// EventType names an event.
type EventType string

// The events Exec emits.
const (
	EventStart  EventType = "start"  // the command started; PID is set
	EventStdout EventType = "stdout" // Data is a chunk of standard output
	EventStderr EventType = "stderr" // Data is a chunk of standard error
	EventExit   EventType = "exit"   // the command ended; Code is set
)

// Event is one thing that happened while a command ran.
type Event struct {
	Type EventType
	// Source names who saw it: "guest" for the agent inside the sandbox, "host" for the
	// provider. A consumer trusts a guest event no more than the code in the guest.
	Source string
	// Time is when the source saw it.
	Time time.Time
	// PID is the command's process id in the guest (EventStart).
	PID int
	// Code is the exit code (EventExit): the status, or 128 plus the signal that ended
	// the command.
	Code int
	// Data is a chunk of output (EventStdout, EventStderr).
	Data []byte
}

// ReasonHostFull is the ErrorInfo reason of a sandbox the host refuses because the guests
// already running, with this one, would pass the host's total memory cap
// (agents.dispatch.firecracker.parent_memory_mib).
const ReasonHostFull = "sandbox_host_full"

// ReasonDiskFull is the ErrorInfo reason of a sandbox the host refuses because its folder
// already holds, with the new sandbox's work disk, more than the host's disk bound
// (--max-disk-mib of `ahto sandbox host`).
const ReasonDiskFull = "sandbox_disk_full"

// ErrHostFull is what a FullError matches with errors.Is.
var ErrHostFull = errors.New("sandbox: the host is full")

// ErrDiskFull is what a FullError over the disk bound matches, besides ErrHostFull.
var ErrDiskFull = errors.New("sandbox: the host's disk is full")

// FullError is the refusal of a sandbox that would pass the host's total memory or process
// cap, or, with Disk, its disk bound. Its message names the setting; callers test
// errors.Is(err, ErrHostFull), not the text.
type FullError struct {
	Msg  string
	Disk bool
}

func (e *FullError) Error() string { return e.Msg }

// Is reports ErrHostFull, and ErrDiskFull for a refusal over the disk bound.
func (e *FullError) Is(target error) bool {
	return target == ErrHostFull || (e.Disk && target == ErrDiskFull)
}

// RefusalReason returns the ErrorInfo reason of a FullError in err's chain, or "".
func RefusalReason(err error) string {
	var f *FullError
	switch {
	case !errors.As(err, &f):
		return ""
	case f.Disk:
		return ReasonDiskFull
	}
	return ReasonHostFull
}

// ErrUnsupported is returned by a provider that cannot run on this system.
var ErrUnsupported = errors.New("sandbox: provider not supported on this system")

// Env returns an exec environment holding the variables of parent whose name is in
// keep (a name ending in "*" keeps a prefix), followed by set. It is the only way an
// outside variable reaches a sandboxed command, so one ahto holds never leaks by
// default.
func Env(parent, keep []string, set ...string) []string {
	return buildEnv(parent, keep, set...)
}

// Validate checks req before a provider runs it.
func (r ExecRequest) Validate() error {
	if len(r.Argv) == 0 || r.Argv[0] == "" {
		return errors.New("sandbox: exec has no program")
	}
	if r.Env == nil {
		return errors.New("sandbox: exec has no environment; nothing is inherited, so pass one (sandbox.Env)")
	}
	for _, a := range r.Argv {
		if strings.IndexByte(a, 0) >= 0 {
			return errors.New("sandbox: exec argument holds a NUL byte")
		}
	}
	seen := make(map[string]bool, len(r.Env))
	for _, kv := range r.Env {
		k, _, ok := strings.Cut(kv, "=")
		switch {
		case !ok || k == "":
			return fmt.Errorf("sandbox: env entry %q is not NAME=value", words.Clip(kv, 40))
		case strings.IndexByte(kv, 0) >= 0:
			return fmt.Errorf("sandbox: env entry %s holds a NUL byte", k)
		case seen[k]:
			return fmt.Errorf("sandbox: env names %s twice", k)
		}
		seen[k] = true
	}
	if r.Dir != "" && !path.IsAbs(r.Dir) {
		return fmt.Errorf("sandbox: working directory %q is not absolute", r.Dir)
	}
	if r.Timeout < 0 {
		return errors.New("sandbox: negative timeout")
	}
	return nil
}

// CleanPath returns p cleaned when it is an absolute guest path that names a file, not
// the root. A provider checks every CopyIn and CopyOut path with it.
func CleanPath(p string) (string, error) {
	if !path.IsAbs(p) || strings.IndexByte(p, 0) >= 0 {
		return "", fmt.Errorf("sandbox: path %q is not absolute", words.Clip(p, 40))
	}
	c := path.Clean(p)
	if c == "/" {
		return "", errors.New("sandbox: path names the root")
	}
	return c, nil
}

// ValidID reports whether id can name a sandbox: 1 to 60 ASCII letters, digits and
// dashes, not starting with a dash. Such an id is safe in a path and a cgroup name.
func ValidID(id string) bool {
	if id == "" || len(id) > 60 || id[0] == '-' {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

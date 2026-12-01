package firecracker

import "time"

// Binary is a file the sandbox host runs or boots, and the sha256 (hex) it must have.
// Without a sha256, the file must already be one only root can change (trustedPath).
type Binary struct {
	Path   string
	SHA256 string
}

// HostOptions configures a sandbox host (StartHost): the one process that needs root. It
// owns the provider (the jailer, the cgroups, the base directory and the uid range) and
// runs sandboxes for one user, who reaches it over a unix socket.
type HostOptions struct {
	// Socket is the path the host listens on. Its folder is made by the host (root's,
	// 0755) and removed when the host stops; the socket is the user's, mode 0600.
	Socket string
	// Dir is the host's own folder, made root's and 0700: the checked copies of the
	// binaries in Dir/bin and the provider's base directory in Dir/base. The host
	// removes what it made in it when it stops, and Dir itself when it is then empty.
	Dir string
	// UID and GID are the user the host serves. Every connection from another uid is
	// refused and logged.
	UID, GID int
	// The binaries and images the provider runs and boots. Each one with a sha256 is
	// copied into Dir/bin and checked; each one without must already be root's.
	Jailer, Firecracker, Kernel, Rootfs Binary
	// Provider holds the provider's other settings (Mkfs, ParentCgroup, UIDBase,
	// MaxSandboxes, BootTimeout). Its paths and BaseDir are set by the host.
	Provider Config
	// ExitWhenIdle, when positive, stops the host once it has run no sandbox and held no
	// connection for this long.
	ExitWhenIdle time.Duration
}

// Where a sandbox host lives unless HostOptions say otherwise.
const (
	DefaultHostSocket = "/run/ahto-sandbox/host.sock"
	DefaultHostDir    = "/var/lib/ahto-sandbox"
)

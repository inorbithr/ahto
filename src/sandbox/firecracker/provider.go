package firecracker

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/inorbithr/ahto/src/sandbox"
	"github.com/inorbithr/ahto/src/sandbox/wire"
)

// Sizes. A Spec field left zero takes the default; one above the maximum is refused.
const (
	DefaultMemMiB  = 512
	DefaultVCPU    = 1
	DefaultWorkMiB = 1024
	MaxMemMiB      = 8192
	MaxVCPU        = 8
	MaxWorkMiB     = 16384

	DefaultUIDBase      = 900000
	DefaultMaxSandboxes = 64
	// DefaultParentMemoryMiB and DefaultParentPIDs are the parent group's memory.max and
	// pids.max: the cap on all guests of a host together.
	DefaultParentMemoryMiB = 2048
	DefaultParentPIDs      = 256
	// DefaultMaxDiskMiB bounds the host's folder: the staged images and every jail's work
	// disk together (8 GiB, eight default work disks).
	DefaultMaxDiskMiB = 8192
)

// Config says where the provider finds its programs and images, and where it keeps its
// jails. Every path must resolve to a file or directory that only root can change: the
// provider runs as root and runs these programs and boots these images.
type Config struct {
	// Jailer and Firecracker are the two binaries of one Firecracker release, at least
	// MinVersion. The jailer copies Firecracker into each jail.
	Jailer      string `yaml:"jailer"`
	Firecracker string `yaml:"firecracker"`
	// Kernel is the guest's uncompressed kernel (vmlinux). Rootfs is the guest's ext4
	// root image, with the guest agent at GuestInit. The sandbox:image task builds both.
	Kernel string `yaml:"kernel"`
	Rootfs string `yaml:"rootfs"`
	// BaseDir holds the jails: <BaseDir>/<firecracker file name>/<id>/root. It is made
	// with mode 0700 when missing. One provider at a time may use it.
	BaseDir string `yaml:"base_dir"`
	// Mkfs is mkfs.ext4, which formats each work disk. Empty means /usr/sbin/mkfs.ext4,
	// then /sbin/mkfs.ext4.
	Mkfs string `yaml:"mkfs"`
	// ParentCgroup is the cgroup v2 group, below the cgroup root, that holds one group
	// per sandbox. Empty means "ahto-sandbox".
	ParentCgroup string `yaml:"parent_cgroup"`
	// ParentMemoryMiB is memory.max of the parent group: the most all guests together may
	// use, and the sum of the guests' own memory.max a new sandbox is admitted under.
	// Zero means 2048. Only the flag --parent-memory-mib of `ahto sandbox host` sets it:
	// the host is started by hand and reads no gateway settings.
	ParentMemoryMiB int `yaml:"-"`
	// ParentPIDs is pids.max of the parent group, and the sum of the guests' pids.max a new
	// sandbox is admitted under. Zero means 256. Only --parent-pids sets it.
	ParentPIDs int `yaml:"-"`
	// MaxDiskMiB bounds the folder BaseDir in MiB: Create refuses a sandbox, with the reason
	// sandbox_disk_full, while the folder holds, with the new sandbox's work disk, more than
	// this. Zero means 8192. Only --max-disk-mib sets it.
	MaxDiskMiB int `yaml:"-"`
	// UIDBase is the first uid (and gid) the jails run as; sandbox slot n runs as
	// UIDBase+n. The range must belong to no user or group of the host. Zero means
	// 900000.
	UIDBase int `yaml:"uid_base"`
	// MaxSandboxes caps the sandboxes alive at once, and so the uid range. Zero means 64.
	MaxSandboxes int `yaml:"max_sandboxes"`
	// BootTimeout bounds Create from the jailer's start to the agent's hello. Zero means
	// 30 seconds.
	BootTimeout time.Duration `yaml:"boot_timeout"`
	// HostSocket, when set, is the socket of a sandbox host (`ahto sandbox host`) that
	// runs the sandboxes as root, so the gateway runs as an ordinary user and the other
	// fields are the host's business (NewRemote).
	HostSocket string `yaml:"host_socket"`
}

var _ sandbox.Provider = (*Provider)(nil)

// Name is "firecracker".
func (p *Provider) Name() string { return "firecracker" }

// Capabilities says what the provider's sandboxes isolate with: a microVM whose only
// way out is the egress gate.
func (p *Provider) Capabilities() sandbox.Capabilities { return capabilities() }

// capabilities is what a Firecracker sandbox offers, run here or through a sandbox host.
func capabilities() sandbox.Capabilities {
	return sandbox.Capabilities{
		Isolation: "microvm", Network: "egress-gate",
		MaxMemMiB: MaxMemMiB, MaxVCPU: MaxVCPU, MaxWorkMiB: MaxWorkMiB,
		MaxCopy: wire.MaxCopy,
	}
}

// withDefaults fills the zero fields of c and checks it.
func (c Config) withDefaults() (Config, error) {
	if c.ParentCgroup == "" {
		c.ParentCgroup = "ahto-sandbox"
	}
	if c.ParentMemoryMiB == 0 {
		c.ParentMemoryMiB = DefaultParentMemoryMiB
	}
	if c.ParentPIDs == 0 {
		c.ParentPIDs = DefaultParentPIDs
	}
	if c.MaxDiskMiB == 0 {
		c.MaxDiskMiB = DefaultMaxDiskMiB
	}
	if c.UIDBase == 0 {
		c.UIDBase = DefaultUIDBase
	}
	if c.MaxSandboxes == 0 {
		c.MaxSandboxes = DefaultMaxSandboxes
	}
	if c.BootTimeout == 0 {
		c.BootTimeout = 30 * time.Second
	}
	for name, p := range map[string]string{
		"Jailer": c.Jailer, "Firecracker": c.Firecracker, "Kernel": c.Kernel, "Rootfs": c.Rootfs, "BaseDir": c.BaseDir,
	} {
		if !filepath.IsAbs(p) {
			return c, fmt.Errorf("firecracker: config %s %q is not an absolute path", name, p)
		}
	}
	switch {
	case c.Mkfs != "" && !filepath.IsAbs(c.Mkfs):
		return c, fmt.Errorf("firecracker: config Mkfs %q is not an absolute path", c.Mkfs)
	case !sandbox.ValidID(c.ParentCgroup):
		return c, fmt.Errorf("firecracker: config ParentCgroup %q is not 1 to 60 letters, digits and dashes", c.ParentCgroup)
	case c.ParentMemoryMiB < 1 || c.ParentMemoryMiB > 1<<22:
		return c, fmt.Errorf("firecracker: %s is %d, outside 1 to %d", flagParentMemory, c.ParentMemoryMiB, 1<<22)
	case c.ParentPIDs < 1 || c.ParentPIDs > 1<<22:
		return c, fmt.Errorf("firecracker: %s is %d, outside 1 to %d", flagParentPIDs, c.ParentPIDs, 1<<22)
	case c.MaxDiskMiB < DefaultWorkMiB || c.MaxDiskMiB > 1<<30:
		return c, fmt.Errorf("firecracker: %s is %d, outside %d to %d", flagMaxDisk, c.MaxDiskMiB, DefaultWorkMiB, 1<<30)
	case c.MaxSandboxes < 1 || c.MaxSandboxes > 4096:
		return c, fmt.Errorf("firecracker: config MaxSandboxes %d is outside 1 to 4096", c.MaxSandboxes)
	case c.UIDBase < 1000 || c.UIDBase+c.MaxSandboxes > 1<<31-2:
		return c, fmt.Errorf("firecracker: config UIDBase %d leaves no room for %d unprivileged ids", c.UIDBase, c.MaxSandboxes)
	case c.BootTimeout < 0:
		return c, errors.New("firecracker: config BootTimeout is negative")
	}
	if err := checkParentCaps(c.ParentMemoryMiB, c.ParentPIDs); err != nil {
		return c, err
	}
	return c, nil
}

// size is what one sandbox gets.
type size struct {
	id      string
	machine machine
	workMiB int
}

// resolve fills spec's defaults and checks it against the maximums.
func resolve(spec sandbox.Spec) (size, error) {
	s := size{id: spec.ID, machine: machine{VCPU: spec.VCPU, MemMiB: spec.MemMiB}, workMiB: spec.WorkMiB}
	if s.id == "" {
		b := make([]byte, 8)
		_, _ = rand.Read(b)
		s.id = "sb-" + hex.EncodeToString(b)
	}
	if s.machine.VCPU == 0 {
		s.machine.VCPU = DefaultVCPU
	}
	if s.machine.MemMiB == 0 {
		s.machine.MemMiB = DefaultMemMiB
	}
	if s.workMiB == 0 {
		s.workMiB = DefaultWorkMiB
	}
	switch {
	case !sandbox.ValidID(s.id):
		return s, fmt.Errorf("firecracker: sandbox id %q is not 1 to 60 letters, digits and dashes", s.id)
	case s.machine.VCPU < 1 || s.machine.VCPU > MaxVCPU:
		return s, fmt.Errorf("firecracker: %d vCPUs is outside 1 to %d", s.machine.VCPU, MaxVCPU)
	case s.machine.MemMiB < 128 || s.machine.MemMiB > MaxMemMiB:
		return s, fmt.Errorf("firecracker: %d MiB of memory is outside 128 to %d", s.machine.MemMiB, MaxMemMiB)
	case s.workMiB < 16 || s.workMiB > MaxWorkMiB:
		return s, fmt.Errorf("firecracker: a %d MiB work disk is outside 16 to %d", s.workMiB, MaxWorkMiB)
	case spec.Egress != nil && len(spec.Egress.Hosts) == 0 && spec.Egress.Route == nil:
		return s, errors.New("firecracker: egress lists no host and no route; pass a nil Egress for no network")
	}
	return s, nil
}

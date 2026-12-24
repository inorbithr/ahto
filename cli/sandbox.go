package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"os/user"
	"strconv"
	"syscall"
	"time"

	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/sandbox"
	"github.com/inorbithr/ahto/src/sandbox/firecracker"
)

// SandboxCommand returns the "sandbox" command: the sandbox host, the one process that
// runs as root so that `ahto serve` can run Firecracker sandboxes as an ordinary user,
// the request that stops it, and a client that runs one command in one guest of it (RFC 0028).
func SandboxCommand() *ucli.Command {
	return &ucli.Command{
		Name:     "sandbox",
		Usage:    "the root sandbox host, its guests, the probe, and a sandboxed program's start line",
		Category: "Tools",
		Commands: []*ucli.Command{sandboxHostCommand(), sandboxStopCommand(), sandboxExecCommand(), sandboxProbeCommand(), sandboxCommandCommand(), sandboxLaunchCommand(), sandboxGateCommand()},
	}
}

// sandboxProbeOptions is what the host's sandbox probe takes from the settings: the
// Firecracker provider's own preflight (firecracker.Availability) for the files
// agents.dispatch.firecracker names.
func sandboxProbeOptions(cfg Settings) sandbox.Options {
	fc := cfg.Agents.Dispatch.Firecracker
	return sandbox.Options{Firecracker: func() sandbox.Item { return firecracker.Availability(fc) }}
}

// sandboxProbeCommand returns "sandbox probe": what this machine offers for an OS-level
// agent sandbox, the report GetSandbox (base_get_sandbox) answers. It changes nothing.
func sandboxProbeCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "probe",
		Usage: "say what this machine offers for an OS-level agent sandbox (Landlock, seccomp, user namespaces, Seatbelt, Firecracker)",
		Description: `Probes the kernel, the Landlock ABI, seccomp filter mode, unprivileged user
namespaces, cgroup v2 delegation and whether this runs in a container (Linux), sandbox-exec
(macOS) and the Firecracker provider's host needs. It reports facts and starts no sandbox;
a gateway answers the same report as GetSandbox.`,
		Flags: []ucli.Flag{outputFlag()},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			cfg, _ := config.FromContext[Settings](ctx)
			r := sandbox.Probe(sandboxProbeOptions(cfg))
			t := table{Header: []string{"ITEM", "STATUS", "VALUE", "REASON"}}
			t.Rows = append(t.Rows, []string{"kernel", "ok", r.Kernel, r.OS + "/" + r.Arch})
			for _, i := range r.Items {
				t.Rows = append(t.Rows, []string{i.Name, i.Status, i.Value, i.Reason})
			}
			return printRecords(cmd, r.Items, r, t)
		},
	}
}

// sandboxHostCommand returns "sandbox host".
func sandboxHostCommand() *ucli.Command {
	str := func(name, usage, value string) ucli.Flag {
		return &ucli.StringFlag{Name: name, Usage: usage, Value: value}
	}
	return &ucli.Command{
		Name:  "host",
		Usage: "run Firecracker sandboxes as root for one user's gateway, until stopped",
		Description: `Run it once with sudo, then run ahto serve as yourself with
agents.dispatch.firecracker.host_socket set to --socket. Only --user may connect.
It stops on "ahto sandbox stop" from that user, on SIGTERM or SIGINT, or after
--exit-when-idle, and then destroys its sandboxes and removes everything it made, within
30 seconds: when that is not done by then it kills every sandbox's processes and exits
with an error, and the next start sweeps what is left (jails, cgroups, sockets).
The host and its folder are bounded by --parent-memory-mib, --parent-pids and --max-disk-mib.`,
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "user", Usage: "the one user who may use the host (not root)", Required: true},
			str("socket", "the socket to listen on; its folder is made and removed by the host", firecracker.DefaultHostSocket),
			str("dir", "the host's own folder for checked copies and the sandboxes' jails; made and removed by the host", firecracker.DefaultHostDir),
			&ucli.StringFlag{Name: "jailer", Usage: "the jailer binary", Required: true},
			str("jailer-sha256", "the jailer's sha256; the host then runs a checked copy", ""),
			&ucli.StringFlag{Name: "firecracker", Usage: "the firecracker binary", Required: true},
			str("firecracker-sha256", "firecracker's sha256; the host then runs a checked copy", ""),
			&ucli.StringFlag{Name: "kernel", Usage: "the guest kernel (vmlinux)", Required: true},
			str("kernel-sha256", "the kernel's sha256; the host then boots a checked copy", ""),
			&ucli.StringFlag{Name: "rootfs", Usage: "the guest root image (ext4)", Required: true},
			str("rootfs-sha256", "the root image's sha256; the host then boots a checked copy", ""),
			str("mkfs", "mkfs.ext4 for the work disks (default: /usr/sbin/mkfs.ext4, then /sbin/mkfs.ext4)", ""),
			str("parent-cgroup", "the cgroup v2 group that holds the sandboxes' groups (default: ahto-sandbox)", ""),
			&ucli.IntFlag{Name: "uid-base", Usage: "the first uid the jails run as (default: 900000)"},
			&ucli.IntFlag{Name: "parent-memory-mib", Usage: "memory.max of the parent group in MiB, the cap on all guests together (default: 2048; at least 640, one default sandbox)"},
			&ucli.IntFlag{Name: "parent-pids", Usage: "pids.max of the parent group, the cap on all guests' processes together; each guest counts 64 (default: 256)"},
			&ucli.IntFlag{Name: "max-disk-mib", Usage: "the most the host's folder may hold in MiB; a sandbox that would pass it is refused with sandbox_disk_full (default: 8192; at least 1024)"},
			&ucli.IntFlag{Name: "max-sandboxes", Usage: "the most sandboxes alive at once (default: 64)"},
			&ucli.DurationFlag{Name: "boot-timeout", Usage: "how long a sandbox may take to boot (default: 30s)"},
			&ucli.DurationFlag{Name: "exit-when-idle", Usage: "stop after running no sandbox and holding no connection this long"},
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			u, err := user.Lookup(cmd.String("user"))
			if err != nil {
				return err
			}
			uid, err := strconv.Atoi(u.Uid)
			if err != nil {
				return fmt.Errorf("user %s has uid %q", u.Username, u.Uid)
			}
			gid, err := strconv.Atoi(u.Gid)
			if err != nil {
				return fmt.Errorf("user %s has gid %q", u.Username, u.Gid)
			}
			if uid == 0 {
				return errors.New("--user is the user whose gateway uses the host, never root")
			}
			if os.Geteuid() != 0 {
				return errors.New("the sandbox host needs root: run it with sudo")
			}
			if err := checkHostBinary(u.Username); err != nil {
				return err
			}
			bin := func(name string) firecracker.Binary {
				return firecracker.Binary{Path: cmd.String(name), SHA256: cmd.String(name + "-sha256")}
			}
			h, err := firecracker.StartHost(firecracker.HostOptions{
				Socket: cmd.String("socket"), Dir: cmd.String("dir"), UID: uid, GID: gid,
				Jailer: bin("jailer"), Firecracker: bin("firecracker"), Kernel: bin("kernel"), Rootfs: bin("rootfs"),
				Provider: firecracker.Config{
					Mkfs: cmd.String("mkfs"), ParentCgroup: cmd.String("parent-cgroup"),
					ParentMemoryMiB: cmd.Int("parent-memory-mib"), ParentPIDs: cmd.Int("parent-pids"), MaxDiskMiB: cmd.Int("max-disk-mib"),
					UIDBase: cmd.Int("uid-base"), MaxSandboxes: cmd.Int("max-sandboxes"),
					BootTimeout: cmd.Duration("boot-timeout"),
				},
				ExitWhenIdle: cmd.Duration("exit-when-idle"),
			})
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, os.Interrupt)
			defer stop()
			log.Info().Str("socket", cmd.String("socket")).Str("user", u.Username).Msg("sandbox host: listening")
			return h.Serve(log.Logger.WithContext(ctx))
		},
	}
}

// checkHostBinary refuses to run the host from an executable that user, or anyone but
// root, can change: the host keeps root for its whole life, so a file the user can rewrite
// would give the user root. It is the rule the host applies to the jailer and the kernel.
func checkHostBinary(user string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if _, err := firecracker.TrustedPath(exe, false); err != nil {
		return fmt.Errorf("the sandbox host runs as root from %s, which %s can change (%w); install a root-owned copy "+
			"and run that one: sudo install -m 0755 -o root -g root %s /usr/local/bin/ahto", exe, user, err, exe)
	}
	return nil
}

// sandboxStopCommand returns "sandbox stop".
func sandboxStopCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "stop",
		Usage: "stop the sandbox host, as its user, and wait until it has removed everything",
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "socket", Usage: "the host's socket", Value: firecracker.DefaultHostSocket},
			&ucli.DurationFlag{Name: "timeout", Usage: "how long to wait for the host to stop", Value: 2 * time.Minute},
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			ctx, cancel := context.WithTimeout(ctx, cmd.Duration("timeout"))
			defer cancel()
			if err := firecracker.StopHost(ctx, cmd.String("socket")); err != nil {
				return err
			}
			log.Info().Msg("sandbox host: stopped")
			return nil
		},
	}
}

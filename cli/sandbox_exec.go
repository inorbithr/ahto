package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/sandbox"
	"github.com/inorbithr/ahto/src/sandbox/firecracker"
)

// sandboxExecCommand returns "sandbox exec": one command in one new guest of a running
// sandbox host, the proof that the host runs a guest within its caps. It is a client of
// the host's socket, like the gateway's Remote provider, and needs no root.
func sandboxExecCommand() *ucli.Command {
	return &ucli.Command{
		Name:      "exec",
		Usage:     "run one command in a new guest of a running sandbox host, print its output and exit with its code",
		ArgsUsage: "-- COMMAND [ARG...]",
		Description: `Makes one guest with --mem-mib of memory on the host at --socket, runs the command in
it as the guest's ordinary user, copies its standard output and standard error here,
destroys the guest and exits with the command's exit code. A host that refuses the
guest because it is full says why (reason sandbox_host_full over --parent-memory-mib
or --parent-pids, sandbox_disk_full over --max-disk-mib of ` + "`ahto sandbox host`" + `) and the
exit code is 1. The guest has no network.

  ahto sandbox exec --mem-mib 512 -- sh -c 'head -n1 /proc/meminfo; uname -r'

It lives in the full build, not the light one: the light build (tag ahto_light) is a
client of ahto query-service only and carries no sandbox command.`,
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "socket", Usage: "the host's socket", Value: firecracker.DefaultHostSocket},
			&ucli.IntFlag{Name: "mem-mib", Usage: "the guest's memory in MiB (default: the provider's, 512)"},
			&ucli.DurationFlag{Name: "timeout", Usage: "end the command, and every process it started, after this long", Value: 10 * time.Minute},
			&ucli.DurationFlag{Name: "boot-timeout", Usage: "how long to wait for the host to make the guest", Value: time.Minute},
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			argv := cmd.Args().Slice()
			if len(argv) == 0 {
				return errors.New("name the command to run after --, for example: ahto sandbox exec -- uname -r")
			}
			bctx, cancel := context.WithTimeout(ctx, cmd.Duration("boot-timeout"))
			r, err := firecracker.NewRemote(bctx, cmd.String("socket"))
			cancel()
			if err != nil {
				return err
			}
			code, err := runSandboxExec(ctx, r, sandbox.Spec{MemMiB: cmd.Int("mem-mib")}, cmd.Duration("boot-timeout"),
				sandbox.ExecRequest{
					Argv: argv, Env: sandbox.Env(nil, nil, guestPathEnv, "HOME="+sandbox.GuestHome),
					UID: sandbox.GuestUser, GID: sandbox.GuestUser, Timeout: cmd.Duration("timeout"),
				}, os.Stdout, os.Stderr)
			if err != nil {
				return err
			}
			if code != 0 {
				return ucli.Exit("", code)
			}
			return nil
		},
	}
}

// guestPathEnv is the PATH of a command in a guest.
const guestPathEnv = "PATH=/usr/local/bin:/usr/bin:/bin"

// runSandboxExec creates one sandbox from spec with p (within boot), runs req in it,
// copies its output to stdout and stderr, destroys the sandbox, and returns the command's
// exit code. A refusal or a failure to run is an error, with the sandbox destroyed.
func runSandboxExec(ctx context.Context, p sandbox.Provider, spec sandbox.Spec, boot time.Duration,
	req sandbox.ExecRequest, stdout, stderr io.Writer) (int, error) {
	cctx, cancel := context.WithTimeout(ctx, boot)
	sb, err := p.Create(cctx, spec)
	cancel()
	if err != nil {
		if reason := sandbox.RefusalReason(err); reason != "" {
			return 0, fmt.Errorf("refused (%s): %w", reason, err)
		}
		return 0, err
	}
	defer func() { // even when ctx ended: the guest must not outlive the command
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if derr := sb.Destroy(dctx); derr != nil {
			_, _ = fmt.Fprintf(stderr, "ahto sandbox exec: destroying sandbox %s: %v\n", sb.ID(), derr)
		}
	}()
	code, err := sb.Exec(ctx, req, func(e sandbox.Event) {
		switch e.Type {
		case sandbox.EventStdout:
			_, _ = stdout.Write(e.Data)
		case sandbox.EventStderr:
			_, _ = stderr.Write(e.Data)
		}
	})
	if err != nil {
		return 0, fmt.Errorf("run in sandbox %s: %w", sb.ID(), err)
	}
	return code, nil
}

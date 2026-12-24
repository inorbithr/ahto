package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"syscall"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/egress"
)

// sandboxGateCommand returns "sandbox gate": the gate of one run by itself, started by the
// one who starts the run (RFC 0061). It is hidden: nobody types it.
func sandboxGateCommand() *ucli.Command {
	return &ucli.Command{
		Name:   "gate",
		Hidden: true,
		Usage:  "serve one sandboxed run's proxy, with the channel as standard input",
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "worktree", Usage: "the folder the program works in", Required: true},
			&ucli.StringFlag{Name: "policy", Usage: "a JSON file of further read and write folders and hosts"},
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			cfg, _ := config.FromContext[Settings](ctx)
			// With no provider this fails here: no port, and nothing read from the channel.
			p, _, err := sandboxPolicy(cfg, cmd.String("worktree"), cmd.String("policy"))
			if err != nil {
				return err
			}
			channel, err := gateChannel(os.Stdin)
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGHUP, syscall.SIGTERM)
			defer stop()
			return egress.ServeRun(ctx, egress.Run{
				Gate:    egress.Gate{Hosts: p.Egress, Ports: p.Ports},
				Channel: channel,
			})
		},
	}
}

// gateChannel takes the channel from f, which must be one end of a connected pair, and
// closes f. The descriptor it returns is closed in a program this one starts (R14).
func gateChannel(f *os.File) (net.Conn, error) {
	conn, err := net.FileConn(f) // a copy of the descriptor, close-on-exec
	if err == nil {
		if _, ok := conn.(*net.UnixConn); !ok {
			_ = conn.Close()
			err = errors.New("another kind of socket")
		}
	}
	if err != nil {
		return nil, fmt.Errorf("the channel is the standard input, which must be one end of a socket pair: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

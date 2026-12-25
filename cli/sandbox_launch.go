package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/sandbox"
	"github.com/inorbithr/ahto/src/sandbox/launch"
)

// holdTimeout bounds making the launcher's hold on its gate.
const holdTimeout = 5 * time.Second

// proxyNames are the variables that hold a gate's address and password.
var proxyNames = []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy"}

// settingsFlags are the root's --env, --config and --lake of this run as arguments, so
// that the launcher reads the same settings; files and folders by their full path.
func settingsFlags(cmd *ucli.Command) ([]string, error) {
	var out []string
	root := cmd.Root()
	if env := root.String("env"); root.IsSet("env") {
		out = append(out, "--env", env)
	}
	for _, file := range root.StringSlice("config") {
		abs, err := filepath.Abs(file)
		if err != nil {
			return nil, err
		}
		out = append(out, "--config", abs)
	}
	if lake := root.String("lake"); lake != "" {
		abs, err := filepath.Abs(lake)
		if err != nil {
			return nil, err
		}
		out = append(out, "--lake", abs)
	}
	return out, nil
}

// sandboxLaunchCommand returns "sandbox launch", which "sandbox command" puts first in its
// start line. It is hidden: nobody types it.
func sandboxLaunchCommand() *ucli.Command {
	return &ucli.Command{
		Name:      "launch",
		Hidden:    true,
		Usage:     "run a program sandboxed in a folder, in a terminal of its own",
		ArgsUsage: "-- <program> [args...]",
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "worktree", Usage: "the folder the program works in", Required: true},
			&ucli.StringFlag{Name: "policy", Usage: "a JSON file of further read and write folders and hosts"},
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			if !cmd.Args().Present() {
				return errors.New("name the program to run after --")
			}
			// Out of the environment first: nothing started from here may see it.
			value := os.Getenv(launch.HoldEnv)
			if err := os.Unsetenv(launch.HoldEnv); err != nil {
				return err
			}
			cfg, _ := config.FromContext[Settings](ctx)
			// With no provider this fails here: no pty, no hold, no program.
			p, active, err := sandboxPolicy(cfg, cmd.String("worktree"), cmd.String("policy"))
			if err != nil {
				return err
			}
			dir, err := filepath.Abs(cmd.String("worktree"))
			if err != nil {
				return err
			}
			var hold *launch.Hold
			var proxy []string
			if value != "" {
				if hold, err = launch.DialHold(os.Getenv("HTTPS_PROXY"), value, holdTimeout); err != nil {
					return err
				}
				for _, name := range proxyNames {
					if v, ok := os.LookupEnv(strings.ToUpper(name)); ok {
						proxy = append(proxy, name+"="+v)
					}
				}
			}
			argv := cmd.Args().Slice()
			code, err := launch.Run(launch.Options{
				In: os.Stdin, Out: os.Stdout, Warn: os.Stderr, Dir: dir, Hold: hold,
				Start: func(terminal string) ([]string, []string, error) {
					p.Terminal = terminal
					start, env, err := active.Command(p, argv)
					if err != nil {
						return nil, nil, err
					}
					return start, sandbox.WithEnv(env, proxy...), nil
				},
			})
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

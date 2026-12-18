package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/ui"
)

// identityStatusCommand is `ahto identity status`: the public face of the sign-in report
// `ahto doctor` prints (signinDoctor.statuses), for a person, a script or an agent that asks
// who this machine signs in as and whether that works. It reads only this machine's keys and
// its copy of the membership log; nothing is asked of the gateway at request time.
func identityStatusCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "status",
		Usage: "show the key each sign-in path uses, whether it works or is refused, why, and the fix",
		Description: "One line per sign-in path, the same lines `ahto doctor` prints in its sign-in section: the command line,\n" +
			"a container's ahto (--helper-prefix), each Claude Code MCP entry and relay that points at ahto. Each shows the key's\n" +
			"fingerprint (never the key), whether it works, and when it is refused why (revoked at a log entry and time, the log\n" +
			"is not here, no key) and what to run. -o json prints the documented shape (docs/identity.md#is-my-sign-in-working).\n" +
			"It exits non-zero when a path is refused.",
		Flags: []ucli.Flag{
			outputFlag(),
			&ucli.StringFlag{Name: "helper-prefix", Usage: "also check the ahto that this command reaches, for a gateway in a container (for example \"docker exec ahto\")"},
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			cfg, _ := config.FromContext[Settings](ctx)
			home, _ := os.UserHomeDir()
			sd := &signinDoctor{cfg: cfg, claudeJSON: claudeJSONPath(home), prefix: cmd.String("helper-prefix"), run: runPrefixed(ctx), handshake: handshakeHelper}
			return printSignInStatus(cmd, sd.statuses())
		},
	}
}

// printSignInStatus prints the statuses as doctor's lines, or as JSON, and fails when a path
// is refused (works is false).
func printSignInStatus(cmd *ucli.Command, st []pathStatus) error {
	checks := make([]check, len(st))
	for i, s := range st {
		checks[i] = s.check
	}
	if cmd.String("output") == "json" {
		// Not records.Write: it escapes < and > in the fix text, which a person reads.
		enc := json.NewEncoder(cmd.Writer)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(st); err != nil {
			return err
		}
	} else if err := printCheckList(cmd, "identity status", checks, st); err != nil {
		return err
	}
	for _, s := range st {
		if s.Works != nil && !*s.Works {
			return fmt.Errorf("identity status: %s is refused (%s)", ui.Clean(s.Name), s.Reason)
		}
	}
	return nil
}

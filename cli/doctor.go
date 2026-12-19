package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/objstore"
	"github.com/inorbithr/ahto/src/sandbox/firecracker"
	"github.com/inorbithr/ahto/src/ui"
	"github.com/inorbithr/ahto/src/upgrade"
)

// check is one line of `ahto doctor`.
type check struct {
	Name    string         `json:"name"`
	Level   git.CheckLevel `json:"level"`
	Message string         `json:"message"`
}

// DoctorCommand returns the "doctor" command, which checks what ahto needs: Git, the
// lake directory and the linked DuckDB. It fails when a check is an error; a warning
// does not fail it.
func DoctorCommand() *ucli.Command {
	return &ucli.Command{
		Name:     "doctor",
		Usage:    "check Git, the lake, DuckDB, the sandbox and every sign-in path",
		Category: "Look after ahto",
		Description: "The sign-in section lists every way this machine signs in to the gateway: the command line\n" +
			"(identity.owner_key_file or the node key), a container's ahto (--helper-prefix, and each prefix an MCP\n" +
			"entry of Claude Code uses), each MCP entry of Claude Code that points at ahto, and each ahto mcp-proxy\n" +
			"relay. For each it prints the key's fingerprint (never the key) and whether the gateway's log has that key\n" +
			"live or revoked, and says what to run when a path is revoked or signs in with the gateway's own node key.",
		Flags: []ucli.Flag{
			outputFlag(),
			&ucli.StringFlag{Name: "helper-prefix", Usage: "also check the ahto that this command reaches, for a gateway in a container (for example \"docker exec ahto\")"},
			&ucli.StringFlag{Name: "key-of", Hidden: true, Usage: "print, as JSON, the key this ahto signs in with for a role (owner, member or an agent key): what a --helper-prefix doctor asks"},
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			cfg, _ := config.FromContext[Settings](ctx)
			if role := cmd.String("key-of"); role != "" {
				return json.NewEncoder(cmd.Root().Writer).Encode(localKeyReport(cfg, role, ""))
			}
			checks := doctor(ctx, cfg.Lake, cfg.Agents.Dispatch, cmd.Root().Version)
			home, _ := os.UserHomeDir()
			sd := &signinDoctor{cfg: cfg, claudeJSON: claudeJSONPath(home), prefix: cmd.String("helper-prefix"), run: runPrefixed(ctx), handshake: handshakeHelper}
			checks = append(checks, sd.checks()...)
			return printCheckList(cmd, "doctor", checks, checks)
		},
	}
}

// printCheckList prints checks as doctor's table (or its marked lines on a terminal), or recs
// as the -o json answer, and fails when a check is an error. `ahto doctor` and
// `ahto identity status` both print through it, so a sign-in path reads the same in each.
func printCheckList(cmd *ucli.Command, name string, checks []check, recs any) error {
	t := table{Header: []string{"CHECK", "RESULT", "DETAIL"}}
	failed := 0
	for _, c := range checks {
		t.Rows = append(t.Rows, []string{c.Name, string(c.Level), c.Message})
		if c.Level == git.CheckError {
			failed++
		}
	}
	if r := fancyOut(cmd); r != nil {
		printChecks(r, checks)
	} else if err := printRecords(cmd, recs, nil, t); err != nil {
		return err
	}
	if failed > 0 {
		return fmt.Errorf("%s: %d of %d checks failed", name, failed, len(checks))
	}
	return nil
}

// printChecks is the doctor's text answer on a terminal: one marked line per check and a
// closing line, in place of the table.
func printChecks(r *ui.Renderer, checks []check) {
	width, failed, warned := 0, 0, 0
	for _, c := range checks {
		width = max(width, len(ui.Clean(c.Name)))
	}
	for _, c := range checks {
		status := string(c.Level)
		switch c.Level {
		case git.CheckError:
			status, failed = "fail", failed+1
		case git.CheckWarn:
			warned++
		}
		r.Result(status, fmt.Sprintf("%-*s  %s", width, ui.Clean(c.Name), r.Paint(ui.Muted, ui.Clean(c.Message))))
	}
	switch {
	case failed > 0:
		r.Summary("fail", fmt.Sprintf("%d of %d checks failed", failed, len(checks)))
	case warned > 0:
		r.Summary("warn", fmt.Sprintf("%s passed, %d with a warning", countChecks(len(checks)-warned), warned))
	default:
		r.Summary("ok", countChecks(len(checks))+" passed")
	}
}

// countChecks is "1 check" or "3 checks".
func countChecks(n int) string {
	if n == 1 {
		return "1 check"
	}
	return fmt.Sprintf("%d checks", n)
}

// doctor runs every check.
func doctor(ctx context.Context, s lake.Settings, d agent.Dispatch, version string) []check {
	checks := []check{checkGit(ctx, s.Git), checkLake(s.Dir), checkDuckDB(ctx)}
	if version != "" {
		checks = append(checks, checkOnPath(version, os.Getenv("PATH"), upgrade.BinaryVersion))
	}
	checks = append(checks, checkSandbox(d)...)
	if c, ok := checkBucket(ctx, os.Getenv); ok {
		checks = append(checks, c)
	}
	return checks
}

// checkOnPath warns when the ahto on PATH is a build from source (a clone's build over a
// release is easy to miss, #1642), or when more than one ahto is on PATH, naming each path
// and version. version is the running binary's; the others are asked through versionOf.
func checkOnPath(version, pathEnv string, versionOf func(string) string) check {
	c := check{Name: "ahto on PATH", Level: git.CheckOK}
	found := upgrade.OnPath(pathEnv, versionOf)
	var warn []string
	if !upgrade.IsRelease(version) {
		warn = append(warn, "this ahto is a build from source ("+ui.Clean(version)+"); `ahto update --force` puts the newest release back")
	}
	if len(found) > 1 {
		list := make([]string, len(found))
		for i, f := range found {
			list[i] = ui.Clean(f.Path) + " " + ui.Clean(f.Version)
		}
		warn = append(warn, fmt.Sprintf("%d ahto on PATH, the first one runs: %s", len(found), strings.Join(list, ", ")))
	}
	if len(warn) > 0 {
		c.Level, c.Message = git.CheckWarn, strings.Join(warn, "; ")
		return c
	}
	c.Message = "one ahto on PATH, a release"
	if len(found) == 0 {
		c.Message = "this ahto is a release"
	}
	return c
}

// checkSandbox runs the Firecracker preflight (firecracker.Preflight, which `ahto sandbox
// host` runs too). A peer that does not use the sandbox, with nothing under
// agents.dispatch set, gets a warning for a failed check instead of an error, so doctor
// does not fail on a laptop; off Linux the one line says the sandbox is not available.
func checkSandbox(d agent.Dispatch) []check {
	fc := d.Firecracker
	configured := d.Accept || fc.HostSocket != "" || fc.Jailer != "" || fc.Firecracker != "" || fc.Kernel != "" || fc.Rootfs != ""
	var out []check
	for _, f := range firecracker.Preflight(fc) {
		c := check{Name: f.Name, Level: git.CheckOK, Message: f.Message}
		if f.Problem {
			c.Level = git.CheckWarn
			if configured {
				c.Level = git.CheckError
			}
		}
		out = append(out, c)
	}
	return out
}

// checkBucket reads the publish bucket's lifecycle through the Cloudflare API and warns when no
// enabled, bucket-wide rule aborts incomplete multipart uploads (scripts/r2-lifecycle.json,
// atlas/rfc/0044). It runs only when the API token, account id and bucket that `ahto bundle
// publish` uses are set, so doctor stays quiet for everyone who does not publish.
func checkBucket(ctx context.Context, getenv func(string) string) (check, bool) {
	if getenv(envPublishAPIToken) == "" || getenv(envPublishAccountID) == "" || getenv(envPublishBucket) == "" {
		return check{}, false
	}
	out := check{Name: "bucket lifecycle"}
	days, err := objstore.AbortRule(ctx, objstore.LifecycleRequest{
		APIBase: publishAPIBase, APIToken: getenv(envPublishAPIToken),
		AccountID: getenv(envPublishAccountID), Bucket: getenv(envPublishBucket),
		Jurisdiction: getenv(envPublishJurisdiction),
	})
	switch {
	case err != nil:
		out.Level, out.Message = git.CheckWarn, "cannot read the lifecycle: "+err.Error()
	case days == 0:
		out.Level, out.Message = git.CheckWarn, "no rule aborts incomplete multipart uploads; apply scripts/r2-lifecycle.json (docs/development.md)"
	case days > objstore.MaxAbortDays:
		out.Level, out.Message = git.CheckWarn, fmt.Sprintf("incomplete multipart uploads are aborted after %d days; more than %d", days, objstore.MaxAbortDays)
	default:
		out.Level, out.Message = git.CheckOK, fmt.Sprintf("incomplete multipart uploads are aborted after %d days", days)
	}
	return out, true
}

func checkGit(ctx context.Context, s git.Settings) check {
	c := check{Name: "git"}
	r, err := git.NewRunner(s, git.Target{})
	var v git.Version
	if err == nil {
		v, err = r.Version(ctx)
	}
	if err != nil {
		c.Level, c.Message = git.CheckError, fmt.Sprintf("%s: %v", s.Binary, err)
		return c
	}
	c.Level, c.Message = git.CheckVersion(v)
	return c
}

func checkLake(dir string) check {
	c := check{Name: "lake", Level: git.CheckOK, Message: dir}
	fi, err := os.Stat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		c.Message = dir + " (not created yet; the first crawl creates it)"
	case err != nil:
		c.Level, c.Message = git.CheckError, err.Error()
	case !fi.IsDir():
		c.Level, c.Message = git.CheckError, dir+" is not a directory"
	}
	return c
}

func checkDuckDB(ctx context.Context) check {
	c := check{Name: "duckdb"}
	v, err := duckDBVersion(ctx)
	if err != nil {
		c.Level, c.Message = git.CheckError, err.Error()
		return c
	}
	c.Level, c.Message = git.CheckOK, "DuckDB "+v+" linked"
	return c
}

// duckDBVersion opens a DuckDB database in memory and asks its version.
func duckDBVersion(ctx context.Context) (string, error) {
	var s duckdb.Settings
	s.SetDefaults()
	db, err := duckdb.Open(ctx, s)
	if err != nil {
		return "", err
	}
	defer func() { _ = db.Close() }()
	return db.Version(ctx)
}

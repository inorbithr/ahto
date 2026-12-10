// Package history is the History bench (atlas/rfc/0031): questions about a repository's
// past (who owns a file, what changes with it, which commit added a line, which commit
// fixed a CVE, what was hot in a month) asked of an agent with plain git, with plain git
// and ahto, and with ahto only. The answers are graded by plain git against the lake's
// mirror, never by ahto's own code, so a bug in ahto cannot grade itself.
package history

import (
	"context"
	"fmt"
	"io"
)

// Usage is the command's help.
const Usage = `bench history: the History bench

  bench history make   [-lake DIR] [-seed N] [-out FILE]   pick the tasks from the mirrors
  bench history make   -cross [-lake DIR] [-out FILE]      pick only the cross_repo tasks (pairs of
                                                           repositories; see cross.json)
  bench history check  [-lake DIR] [-tasks FILE]           compute every task's truth;
                                                           fail on any without one
  bench history run    [flags]                             run the arms, one JSON line per run
  bench history claude-code [flags]                        Claude Code arms, billing-guarded
                                                           (arms of the History bench)
  bench history report [-in FILE] [-tasks FILE] [-json] [-mcp URL]  pass@1, pass^k, tokens, time,
                                                           dollars, paired CIs; -json writes
                                                           the ahto.bench.history/v1 document
  bench history config [-in FILE] [-mcp URL] [-json]       the baseline every arm runs under
                                                           (prompts, tools, limits, rates)
  bench history diagnose [-in FILE] [-tries]               where saved runs' tokens and tool
                                                           calls went, per arm
  bench history grade  [-lake DIR] -task ID -answer TEXT   grade one answer

ahto bench run --repo picks the tasks from any repository at run time and runs them.

run flags:
  -lake DIR       the lake (default: ahto's)
  -mcp URL        ahto's MCP over streamable HTTP (default http://127.0.0.1:9090/mcp)
  -arms LIST      files_git,files_git_ahto,ahto_only
  -seeds N        runs per task and arm (default 5)
  -only LIST      task ids or families to run (default all)
  -model NAME     the claude model, a full id (default claude-sonnet-5-5)
  -max-turns N    tool rounds per run (default 25)
  -timeout D      per run (default 10m)
  -local-sandbox SOCKET  fix tasks: run files_git_ahto in this machine's sandbox (Linux with KVM), no peer, no MCP; records phases
  -work DIR       where the plain git clones go (default a temporary folder)
  -out FILE       the JSON lines (default history-runs.jsonl); runs already in it are skipped
  -max-usd X      stop before the runs in -out could cost more than X dollars (default no cap)
  -run-usd X      the most one run may spend, and the cap's reserve per run (default no limit)

claude-code runs the questions inside Claude Code (claude -p) on a subscription login:
  claude-code             print the number of claude -p runs and stop
  claude-code -first-call make one trivial call, to check the Console shows no API usage
  claude-code -confirm    record that it was checked (no model call)
  claude-code -go         run the tries one at a time; a rerun skips the finished ones
  It refuses to start with an API or cloud credential in the environment or without a
  claude.ai login, and stops at a rate or usage limit. -mcp defaults to the public demo.
`

// Main runs a subcommand and returns the exit status.
func Main(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "help" || args[0] == "--help" {
		_, _ = fmt.Fprint(stdout, Usage)
		return 0
	}
	var err error
	switch args[0] {
	case "make":
		err = cmdMake(ctx, args[1:], stdout)
	case "check":
		err = cmdCheck(ctx, args[1:], stdout)
	case "run":
		err = cmdRun(ctx, args[1:], stdout, stderr)
	case "claude-code":
		err = cmdClaudeCode(ctx, args[1:], stdout, stderr)
	case "report":
		err = cmdReport(ctx, args[1:], stdout)
	case "config":
		err = cmdConfig(ctx, args[1:], stdout)
	case "diagnose":
		err = cmdDiagnose(args[1:], stdout)
	case "grade":
		err = cmdGrade(ctx, args[1:], stdout)
	default:
		_, _ = fmt.Fprintf(stderr, "bench history: unknown command %q\n\n%s", args[0], Usage)
		return 2
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "bench history %s: %v\n", args[0], err)
		return 1
	}
	return 0
}

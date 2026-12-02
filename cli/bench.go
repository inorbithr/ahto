package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"
	"golang.org/x/term"

	"github.com/inorbithr/ahto/src/agent"
	bench "github.com/inorbithr/ahto/src/bench/history"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/syncer"
)

// BenchCommand is ahto bench: the History bench of atlas/rfc/0031 on any repository.
func BenchCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "bench",
		Usage: "measure what ahto saves an agent on a repository's history",
		Description: `The History bench asks a coding agent questions about a
repository's history, with plain files and git, with ahto alone, or with both, and
grades each answer against the truth plain git computes.`,
		Category: "Tools",
		Commands: []*ucli.Command{benchRunCommand(), {
			Name:            "history",
			Usage:           "the bench's own tools: make, check, run, report and grade on a lake",
			Description:     "The same as the bench binary's history command; ahto bench history help lists them.",
			SkipFlagParsing: true,
			Action: func(ctx context.Context, cmd *ucli.Command) error {
				if code := bench.Main(ctx, cmd.Args().Slice(), cmd.Root().Writer, cmd.Root().ErrWriter); code != 0 {
					return ucli.Exit("", code)
				}
				return nil
			},
		}},
	}
}

func benchRunCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "run",
		Usage: "run the History bench on a repository and compare ahto with files and git",
		Description: `Syncs --repo into the lake (a URL, a local repository, or a name or id of the lake),
picks --questions questions per family from its history at its head, runs each
on every arm with the claude agent, and prints right answers, dollars and seconds
per question, per family and overall. ahto's tools come from an MCP server this
command starts on a free loopback port, unless --mcp names one.

The runs go to --out, one JSON line each; a second run with the same flags runs
only what is missing. --json writes the ahto.bench.history/v1 document.

It needs the claude CLI, signed in, or agents.claude.auth api_key with
AHTO_AGENTS_CLAUDE_API_KEY. A run costs money: it prints the number of runs and
a rough price first, and asks, unless --yes.`,
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "repo", Usage: "a URL, a local repository, or a repository of the lake by name or id", Required: true},
			&ucli.StringFlag{Name: "families", Value: strings.Join(bench.PickedFamilies, ","), Usage: "the families of questions, comma separated"},
			&ucli.IntFlag{Name: "questions", Value: 3, Usage: "questions per family"},
			&ucli.IntFlag{Name: "seeds", Value: 1, Usage: "runs of each question on each arm"},
			&ucli.StringFlag{Name: "arms", Value: bench.FilesGit + "," + bench.AhtoOnly, Usage: "the arms, comma separated: " + strings.Join(bench.Arms, ", ")},
			&ucli.StringFlag{Name: "model", Value: agent.ClaudeSonnet, Usage: "the claude model, a full id"},
			&ucli.IntFlag{Name: "max-turns", Value: 25, Usage: "tool rounds per run"},
			&ucli.DurationFlag{Name: "timeout", Value: 10 * time.Minute, Usage: "per run"},
			&ucli.IntFlag{Name: "parallel", Value: 4, Usage: "runs at once"},
			&ucli.FloatFlag{Name: "max-usd", Usage: "stop before the runs in --out could cost more dollars than this (0: no cap)"},
			&ucli.FloatFlag{Name: "run-usd", Usage: "the most dollars one run may spend, and the cap's reserve per run (0: no limit)"},
			&ucli.StringFlag{Name: "out", Usage: "the runs, one JSON line each (default ahto-bench-<repository>.jsonl)"},
			&ucli.StringFlag{Name: "json", Usage: "also write the ahto.bench.history/v1 document to this file"},
			&ucli.StringFlag{Name: "mcp", Usage: "ahto's MCP over streamable HTTP (default one this command starts)"},
			&ucli.BoolFlag{Name: "yes", Aliases: []string{"y"}, Usage: "run without asking"},
		},
		Action: benchRun,
	}
}

// benchFlags is ahto bench run's flags, checked.
type benchFlags struct {
	families, arms   []string
	questions, seeds int
}

func parseBenchFlags(cmd *ucli.Command) (benchFlags, error) {
	f := benchFlags{families: splitComma(cmd.String("families")), arms: splitComma(cmd.String("arms")),
		questions: cmd.Int("questions"), seeds: cmd.Int("seeds")}
	if err := bench.CheckArms(f.arms); err != nil {
		return f, fmt.Errorf("--arms: %w", err)
	}
	if len(f.families) == 0 {
		return f, errors.New("--families: no family given")
	}
	for _, fam := range f.families {
		if !slices.Contains(bench.PickedFamilies, fam) {
			return f, fmt.Errorf("--families: unknown family %q; the families are %s", fam, strings.Join(bench.PickedFamilies, ", "))
		}
	}
	if f.questions < 1 {
		return f, fmt.Errorf("--questions %d is below 1", f.questions)
	}
	if f.seeds < 1 {
		return f, fmt.Errorf("--seeds %d is below 1", f.seeds)
	}
	for _, n := range []string{"max-turns", "parallel"} {
		if cmd.Int(n) < 1 {
			return f, fmt.Errorf("--%s %d is below 1", n, cmd.Int(n))
		}
	}
	return f, nil
}

func splitComma(s string) []string {
	var out []string
	for p := range strings.SplitSeq(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// newBenchAgent, when set, gives the agents of ahto bench run instead of claude; tests
// set it.
var newBenchAgent func(servers map[string]agent.MCPServer) (agent.Agent, error)

// signInHelp is how to make the claude agent ready for a bench run.
const signInHelp = "sign the claude CLI in (claude auth login, or CLAUDE_CODE_OAUTH_TOKEN from claude setup-token), " +
	"or set agents.claude.auth to api_key and the key in AHTO_AGENTS_CLAUDE_API_KEY"

// agentReady says why the claude agent of c cannot run a bench, or nil when it can.
// Tests replace it.
var agentReady = func(ctx context.Context, c agent.Config, version string) error {
	s := agent.Settings{Enabled: true, Default: agent.Claude, Claude: c}
	s.SetDefaults()
	s.Claude.Enabled = true
	a, err := agent.NewRegistry(s, agent.Options{Version: version}).Get(agent.Claude)
	if err != nil {
		return err
	}
	if st := a.Check(ctx); !st.Ready {
		return fmt.Errorf("the claude agent is not ready: %s; %s", st.Reason, signInHelp)
	}
	if s.Claude.Auth != agent.AuthSubscription || os.Getenv("CLAUDE_CODE_OAUTH_TOKEN") != "" {
		return nil
	}
	// A subscription signs in through the CLI. A CLI too old for auth status says
	// nothing here, and the first run tells.
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, s.Claude.Binary, "auth", "status", "--json").Output() //nolint:gosec // the configured claude binary
	var st struct {
		LoggedIn *bool `json:"loggedIn"`
	}
	if json.Unmarshal(out, &st) == nil && st.LoggedIn != nil && !*st.LoggedIn {
		return fmt.Errorf("the claude CLI is not signed in; %s", signInHelp)
	}
	return nil
}

func benchRun(ctx context.Context, cmd *ucli.Command) error {
	f, err := parseBenchFlags(cmd)
	if err != nil {
		return err
	}
	cfg, _ := config.FromContext[Settings](ctx)
	if newBenchAgent == nil {
		if err := agentReady(ctx, cfg.Agents.Claude, cmd.Root().Version); err != nil {
			return err
		}
	}
	stdout, stderr := cmd.Root().Writer, cmd.Root().ErrWriter

	cfg, row, err := benchSync(ctx, cmd, cfg, cmd.String("repo"))
	if err != nil {
		return err
	}
	ctx = config.WithContext(ctx, cfg)
	pin, err := benchHead(ctx, cfg.Lake, row)
	if err != nil {
		return err
	}
	p := bench.Pin{Repo: row.DisplayName, ID: row.RepoID, Commit: pin, Share: f.questions, Security: f.questions,
		Families: f.families, Lenient: true}
	ts, err := bench.MakeTasks(ctx, cfg.Lake.Dir, p, bench.DefaultSeed)
	if err != nil {
		return fmt.Errorf("picking the questions of %s: %w", row.DisplayName, err)
	}
	none := map[string]string{}
	for _, fam := range f.families {
		if !slices.ContainsFunc(ts, func(t bench.Task) bool { return t.Family == fam }) {
			none[fam] = "the history at " + pin[:12] + " gives none"
			if fam == bench.SecurityFix {
				none[fam] = "no commit message names a CVE"
			}
		}
	}
	if len(ts) == 0 {
		return fmt.Errorf("%s at %s gives no question in %s", row.DisplayName, pin[:12], strings.Join(f.families, ", "))
	}

	o := bench.RunOptions{
		Lake: cfg.Lake.Dir, MCPURL: cmd.String("mcp"), Model: cmd.String("model"), Arms: f.arms, Seeds: f.seeds,
		MaxTurns: cmd.Int("max-turns"), Parallel: cmd.Int("parallel"), Timeout: cmd.Duration("timeout"),
		MaxUSD: cmd.Float("max-usd"), RunUSD: cmd.Float("run-usd"),
		Out: cmd.String("out"), Claude: cfg.Agents.Claude, NewAgent: newBenchAgent,
	}
	if o.Out == "" {
		o.Out = "ahto-bench-" + fileSafe.ReplaceAllString(path.Base(row.DisplayName), "-") + ".jsonl"
	}
	est, err := bench.EstimateRuns(o, ts)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stderr, "%s at %s: %s, %s, %s\n", row.DisplayName, pin[:12],
		count(len(ts), "question"), count(len(f.arms), "arm"), count(f.seeds, "seed"))
	for _, fam := range f.families {
		if why, ok := none[fam]; ok {
			_, _ = fmt.Fprintf(stderr, "  %s: none, %s\n", fam, why)
		}
	}
	wall := time.Duration(est.Seconds / float64(o.Parallel) * float64(time.Second))
	if wall >= time.Minute {
		wall = wall.Round(time.Minute)
	} else {
		wall = wall.Round(time.Second)
	}
	_, _ = fmt.Fprintf(stderr, "%d runs to do, about $%.2f and %s at --parallel %d (estimated from %s)\n",
		est.Runs, est.USD, wall, o.Parallel, est.From)
	if est.Runs > 0 {
		if err := confirmRun(cmd); err != nil {
			return err
		}
	}

	if o.MCPURL == "" && (slices.Contains(f.arms, bench.AhtoOnly) || slices.Contains(f.arms, bench.FilesGitAhto)) {
		url, token, stop, err := serveLocal(ctx, cmd)
		if err != nil {
			return fmt.Errorf("starting ahto's MCP: %w", err)
		}
		defer stop()
		o.MCPURL, o.WriteToken = url, token
	}
	if o.Work, err = os.MkdirTemp("", "ahto-bench-*"); err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(o.Work) }()
	if err := bench.Run(ctx, o, ts, stderr, stderr); err != nil {
		return err
	}

	recs, err := bench.ReadRecords(o.Out)
	if err != nil {
		return err
	}
	recs = bench.Select(recs, ts, f.arms, f.seeds)
	_, _ = fmt.Fprintf(stdout, "%s at %s, %s, %s\n\n", row.DisplayName, pin[:12], o.Model, count(f.seeds, "seed"))
	bench.Compare(stdout, recs, f.families, none)
	if j := cmd.String("json"); j != "" {
		if err := bench.WriteDocument(j, recs, ts); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(stderr, "wrote %s\n", j)
	}
	return nil
}

// stdinTerminal is whether a person can answer on stdin; tests replace it.
var stdinTerminal = func() bool { return term.IsTerminal(int(os.Stdin.Fd())) } //nolint:gosec // a file descriptor fits an int

// count says n things, in the singular for one.
func count(n int, thing string) string {
	if n == 1 {
		return "1 " + thing
	}
	return fmt.Sprintf("%d %ss", n, thing)
}

var fileSafe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// confirmRun asks on a terminal whether to spend the estimate; --yes skips the question.
func confirmRun(cmd *ucli.Command) error {
	if cmd.Bool("yes") {
		return nil
	}
	if !stdinTerminal() {
		return errors.New("not a terminal to ask on; pass --yes to run")
	}
	_, _ = fmt.Fprint(cmd.Root().ErrWriter, "Run? [y/N] ")
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
		return errors.New("not run")
	}
	return nil
}

// benchSync crawls raw into the lake and returns the settings whose lake holds it and its
// row. A repository already in the lake is synced as ahto crawl would sync it again, from
// its remote with its selection, into the same repository: never a second copy.
func benchSync(ctx context.Context, cmd *ucli.Command, cfg Settings, raw string) (Settings, lake.RepositoryRow, error) {
	in, inErr := crawl.ResolveInput(cfg.Lake, raw)
	name := raw
	if inErr == nil {
		name = in.Remote.IdentityKey
		// The lake lake.locations gives this repository, as for ahto crawl.
		cfg.Lake.Dir = placeInputs(cmd, cfg.Lake, []crawl.Input{in})[0].dir
	}
	l, err := lake.Open(ctx, cfg.Lake, lake.Write)
	if err != nil {
		return cfg, lake.RepositoryRow{}, err
	}
	defer func() { _ = l.Close() }()
	version := cmd.Root().Version
	_, again, o, err := syncer.Again(l, name, version)
	switch {
	case err == nil:
		in = again
	case inErr == nil:
		o = crawl.Options{AhtoVersion: version}
	default:
		return cfg, lake.RepositoryRow{}, fmt.Errorf("--repo %s: not a URL, a local repository or a repository of the lake: %w", raw, errors.Join(inErr, err))
	}
	view := newCrawlView(cmd.Root().ErrWriter)
	defer view.close()
	o.Progress = view.report
	res, err := syncer.Run(ctx, l, in, o, syncer.RefreshOptions{Progress: view.report}, log.Logger)
	if err != nil {
		return cfg, lake.RepositoryRow{}, fmt.Errorf("syncing %s: %w", raw, err)
	}
	view.close()
	c, err := crawl.LoadCatalog(l)
	if err != nil {
		return cfg, lake.RepositoryRow{}, err
	}
	row, err := c.Find(res.RepoID)
	return cfg, row, err
}

// benchHead is the commit at the head of row's default branch, as the query engine reads
// it: the pin every question is asked at.
func benchHead(ctx context.Context, s lake.Settings, row lake.RepositoryRow) (string, error) {
	l, err := lake.Open(ctx, s, lake.Read)
	if err != nil {
		return "", err
	}
	defer func() { _ = l.Close() }()
	e, err := query.Open(ctx, l)
	if err != nil {
		return "", err
	}
	defer func() { _ = e.Close() }()
	r, err := e.Repo(row)
	if err != nil {
		return "", err
	}
	oid, err := r.Head(ctx, "commit")
	if err != nil {
		return "", fmt.Errorf("the head of %s: %w", row.DisplayName, err)
	}
	return string(oid), nil
}

// serveLocal serves ahto's MCP, as ahto serve does, on a free loopback port of this
// process, and returns its URL, the write token its function_call needs and how to stop it.
func serveLocal(ctx context.Context, cmd *ucli.Command) (url, token string, stop func(), err error) {
	g, start, closeAll, err := gateway(ctx, cmd, nil, nil)
	if err != nil {
		return "", "", nil, err
	}
	lis, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		closeAll()
		return "", "", nil, err
	}
	start()
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- protocol.ServeListener(ctx, g, lis) }()
	return "http://" + lis.Addr().String() + "/mcp", g.WriteToken(), func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			log.Debug().Err(err).Msg("ahto's MCP for the bench")
		}
		closeAll()
	}, nil
}

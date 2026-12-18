package cli

import (
	"context"
	"crypto"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/records"
	"github.com/inorbithr/ahto/src/ui"
	"github.com/inorbithr/ahto/src/workspace"
)

// AgentCommand returns the "agent" command: run a coding agent through the gateway, on
// this machine or on a peer in a sandbox (atlas/rfc/0030), and read the run table.
func AgentCommand() *ucli.Command {
	return &ucli.Command{
		Name:        "agent",
		Usage:       "run a coding agent here or on a peer, and read its runs",
		Description: "Calls the agent service of the gateway at --listen, or at protocol.listen. A gateway on this machine is signed in to with this node's key.",
		Category:    "Agents and peers",
		Flags: []ucli.Flag{
			gatewayFlag(""),
		},
		Commands: []*ucli.Command{agentRun(), agentRuns(), agentTap()},
	}
}

func agentRun() *ucli.Command {
	return &ucli.Command{
		Name:  "run",
		Usage: "run an agent on a task and print what it does",
		Description: "Without --on the agent works in <repo>, a folder on this machine. With --on it runs on that peer of agents.dispatch.peers " +
			"in a sandbox, on a clean checkout of <repo> at a commit: <repo> is a folder, whose origin and HEAD are used (push the commit first), " +
			"or a repository URL with --commit. The run ends with a summary of the patch; --patch writes it and --apply stages it in the folder.",
		ArgsUsage: "<agent> <repo> <task>",
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "on", Usage: "run on this peer of agents.dispatch.peers"},
			&ucli.StringFlag{Name: "provider", Usage: "the peer's sandbox provider (default " + agent.DefaultProvider + ")"},
			&ucli.StringFlag{Name: "commit", Usage: "with --on, the full commit hash to check out; default the folder's HEAD"},
			&ucli.StringSliceFlag{Name: "egress-host", Usage: "with --on, a host the sandbox may reach besides the model API; repeat for more"},
			&ucli.StringSliceFlag{Name: "edit-path", Usage: "with --on, a file or folder (relative to the repository's top) the run may change; a patch that changes others is refused by --apply; repeat for more"},
			&ucli.BoolFlag{Name: "mcp", Usage: "with --on, also give the run ahto's MCP at the peer, read-only on the run's repository (the peer must allow it with agents.claude.sandbox_mcp, else the run is refused)"},
			&ucli.StringFlag{Name: "model", Usage: "a full model id from the agent's models; default the agent's for the job"},
			&ucli.IntFlag{Name: "max-turns", Usage: "stop after this many rounds; 0 is the agent's default"},
			&ucli.StringFlag{Name: "patch", Usage: "with --on, write the run's diff to this file"},
			&ucli.BoolFlag{Name: "apply", Usage: "with --on and a folder, stage the run's diff in it (git diff --cached shows it)"},
		},
		Action: runAgent,
	}
}

// runAgent is `ahto agent run`.
func runAgent(ctx context.Context, cmd *ucli.Command) error {
	args := cmd.Args().Slice()
	if len(args) != 3 || args[2] == "" {
		return errors.New(`give the agent, the repository and the task: ahto agent run <agent> <repo> "<task>"`)
	}
	cfg, _ := config.FromContext[Settings](ctx)
	req, local, err := runRequest(ctx, cmd, cfg, args[0], args[1], args[2])
	if err != nil {
		return err
	}
	if (cmd.String("patch") != "" || cmd.Bool("apply")) && req.GetOn() == "" {
		return errors.New("--patch and --apply are for a run on a peer: set --on; here the agent changes the folder itself")
	}
	if cmd.Bool("apply") && local == "" {
		return errors.New("--apply needs <repo> to be a folder on this machine")
	}
	return withAgents(ctx, cmd, func(ctx context.Context, ac agentv1.AgentServiceClient) error {
		stream, err := ac.Run(ctx, req)
		if err != nil {
			return err
		}
		var (
			id    string
			patch *agent.Patch
			res   agent.Result
			fail  error
		)
		for {
			m, err := stream.Recv()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return err
			}
			if id == "" && m.GetRunId() != "" {
				id = m.GetRunId()
				where := "here"
				if req.GetOn() != "" {
					where = "on " + req.GetOn()
				}
				_, _ = fmt.Fprintf(cmd.ErrWriter, "run %s %s\n", id, where)
			}
			e := agent.EventFromPB(m.GetEvent())
			switch e.Kind {
			case agent.EventPatch:
				patch = e.Patch
			case agent.EventUsage:
				if e.Usage != nil {
					res.Usage = *e.Usage
				}
			case agent.EventError:
				fail = errors.New(agent.Printable(e.Text))
			case agent.EventDone:
				res.Text = e.Text
			}
			printEvent(cmd.ErrWriter, e)
		}
		if res.Text != "" {
			_, _ = fmt.Fprintln(cmd.Writer, agent.Printable(res.Text))
		}
		if u := res.Usage; u.InputTokens+u.OutputTokens > 0 {
			_, _ = fmt.Fprintf(cmd.ErrWriter, "usage: %d in, %d out, %d turns\n", u.InputTokens, u.OutputTokens, u.Turns)
		}
		if patch != nil {
			_, _ = fmt.Fprintf(cmd.Writer, "\npatch\n%s\n", indent(agent.Printable(agent.PatchText(patch))))
			if err := keepPatch(ctx, cmd, cfg, local, req.GetCommit(), patch); err != nil {
				return err
			}
		}
		if fail != nil && id != "" {
			return fmt.Errorf("run %s: %w", id, fail)
		}
		return fail
	})
}

// runRequest is the request of `ahto agent run`. Without --on repo is a folder here and
// goes as dir. With --on no path of this machine goes to the peer: a folder becomes its
// origin URL and a commit, a URL goes as it is with --commit. local is the folder, ""
// for a URL.
func runRequest(ctx context.Context, cmd *ucli.Command, cfg Settings, name, repo, prompt string) (req *agentv1.RunRequest, local string, err error) {
	req = &agentv1.RunRequest{
		Name: name, Prompt: prompt, Model: cmd.String("model"), MaxTurns: int32(cmd.Int("max-turns")),
		On: cmd.String("on"), Provider: cmd.String("provider"), EgressHosts: cmd.StringSlice("egress-host"),
		EditPaths: cmd.StringSlice("edit-path"), Mcp: cmd.Bool("mcp"),
	}
	if _, err := workspace.ParseScope(req.EditPaths); err != nil {
		return nil, "", fmt.Errorf("--edit-path: %w", err)
	}
	isDir := false
	if st, err := os.Stat(repo); err == nil && st.IsDir() {
		isDir = true
		if repo, err = filepath.Abs(repo); err != nil {
			return nil, "", err
		}
	}
	if req.On == "" {
		if req.Provider != "" || cmd.String("commit") != "" || len(req.EgressHosts) > 0 || len(req.EditPaths) > 0 || req.Mcp {
			return nil, "", errors.New("--provider, --commit, --egress-host, --edit-path and --mcp are for a run on a peer: set --on")
		}
		if !isDir {
			return nil, "", fmt.Errorf("%s is not a folder on this machine; to run on a peer from a repository URL, set --on and --commit", repo)
		}
		req.Dir = repo
		return req, repo, nil
	}
	if !isDir {
		if cmd.String("commit") == "" {
			return nil, "", errors.New("a repository URL needs --commit, the full commit hash to check out")
		}
		req.RepoUrl, req.Commit = repo, cmd.String("commit")
		return req, "", nil
	}
	r, err := git.NewRunner(cfg.Lake.Git, git.Target{})
	if err != nil {
		return nil, "", err
	}
	out := func(args ...string) (string, error) {
		b, err := r.Run(ctx, "", nil, append([]string{"-C", repo}, args...)...)
		return strings.TrimSpace(string(b)), err
	}
	if req.RepoUrl, err = out("remote", "get-url", "origin"); err != nil {
		return nil, "", fmt.Errorf("%s has no origin remote for the peer to fetch from: %w", repo, err)
	}
	rev := "HEAD"
	if c := cmd.String("commit"); c != "" {
		rev = c
	}
	if req.Commit, err = out("rev-parse", "--verify", "--end-of-options", rev+"^{commit}"); err != nil {
		return nil, "", fmt.Errorf("%s: no commit %s: %w", repo, rev, err)
	}
	if dirty, err := out("status", "--porcelain", "--untracked-files=no"); err == nil && dirty != "" {
		_, _ = fmt.Fprintf(cmd.ErrWriter, "note: the changes not committed in %s stay here; the peer checks out %s\n", repo, req.Commit)
	}
	return req, repo, nil
}

// keepPatch writes the run's diff to --patch and stages it in local with --apply, once
// the diff matches its sha256 and starts from commit, the commit the run asked for.
func keepPatch(ctx context.Context, cmd *ucli.Command, cfg Settings, local, commit string, p *agent.Patch) error {
	file, apply := cmd.String("patch"), cmd.Bool("apply")
	if file == "" && !apply {
		return nil
	}
	if p.Truncated {
		return fmt.Errorf("the diff is too large to send (over %d bytes); only its sha256 came back", agent.MaxDiff)
	}
	if err := p.Check(commit); err != nil {
		return fmt.Errorf("the patch is not kept: %w", err)
	}
	if file != "" {
		if err := os.WriteFile(file, p.Diff, 0o600); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(cmd.ErrWriter, "wrote the diff to %s\n", file)
	}
	if !apply || len(p.Diff) == 0 {
		return nil
	}
	base, _, err := git.ParseOID(p.BaseCommit)
	if err != nil {
		return fmt.Errorf("the patch's base commit: %w", err)
	}
	r, err := git.NewRunner(cfg.Lake.Git, git.Target{})
	if err != nil {
		return err
	}
	scope, err := workspace.ParseScope(cmd.StringSlice("edit-path"))
	if err != nil {
		return fmt.Errorf("--edit-path: %w", err)
	}
	if err := workspace.New(r, agent.MaxDiff).ApplyIn(ctx, local, base, p.Diff, scope); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(cmd.ErrWriter, "staged the diff in %s; review it with git diff --cached\n", local)
	return nil
}

// printEvent writes one event of a run as a line of progress.
func printEvent(w io.Writer, e agent.Event) {
	r := ui.For(w)
	switch e.Kind {
	case agent.EventToolCall:
		if t := e.Tool; t != nil {
			r.Styled(ui.Muted, fmt.Sprintf("> %s %s", flat(t.Name, 80), flat(string(t.Input), 160)))
		}
	case agent.EventToolResult:
		if t := e.Tool; t != nil && t.IsError {
			r.Styled(ui.Fail, "! "+flat(t.Output, 160))
		}
	case agent.EventText:
		r.Println(flat(e.Text, 400))
	case agent.EventError:
		r.Styled(ui.Fail, "error: "+agent.Printable(e.Text))
	case agent.EventCancelled:
		r.Styled(ui.Muted, "cancelled: "+flat(e.Text, 400))
	}
}

// flat is s on one line, cut to n runes, with no control characters (words.Printable):
// what it shows came from an agent or a peer.
func flat(s string, n int) string {
	return clip(strings.Join(strings.Fields(agent.Printable(s)), " "), n)
}

// indent puts two spaces before every line of s.
func indent(s string) string { return "  " + strings.ReplaceAll(s, "\n", "\n  ") }

func agentRuns() *ucli.Command {
	return &ucli.Command{
		Name:      "runs",
		Usage:     "list the runs of the run table, or print one run and its events",
		ArgsUsage: "[run-id]",
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "agent", Usage: "only the runs of this agent"},
			&ucli.StringFlag{Name: "peer", Usage: "only the runs this peer holds or held: a dispatch peer's name"},
			&ucli.StringSliceFlag{Name: "state", Usage: "only runs in these states: queued, assigned, running, finished, failed, lost, cancelled, or live; repeat for more"},
			&ucli.IntFlag{Name: "limit", Value: 50, Usage: "at most this many runs"},
			outputFlag(),
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			return withAgents(ctx, cmd, func(ctx context.Context, ac agentv1.AgentServiceClient) error {
				if id := cmd.Args().First(); id != "" {
					return printRun(ctx, cmd, ac, id)
				}
				out, err := ac.ListRuns(ctx, &agentv1.ListRunsRequest{
					Agent: cmd.String("agent"), Peer: cmd.String("peer"), States: cmd.StringSlice("state"), PageSize: int32(cmd.Int("limit")),
				})
				if err != nil {
					return err
				}
				t := newTable(len(out.GetRuns()), "ID", "AGENT", "PEER", "STATE", "CREATED", "TURNS", "TOOLS", "FAILED", "ERROR")
				for _, r := range out.GetRuns() {
					t.Add(r.GetId(), r.GetAgent(), r.GetPeer(), r.GetState(), stamp(r.GetCreatedAt()),
						fmt.Sprint(r.GetTurns()), fmt.Sprint(r.GetToolCalls()), fmt.Sprint(r.GetFailedToolCalls()), records.Dash(flat(r.GetError(), 80)))
				}
				return printProto(cmd, out.GetRuns(), out, t)
			})
		},
	}
}

// printRun prints run id and its whole log.
func printRun(ctx context.Context, cmd *ucli.Command, ac agentv1.AgentServiceClient, id string) error {
	run, err := ac.GetRun(ctx, &agentv1.GetRunRequest{Id: id})
	if err != nil {
		return err
	}
	all := &agentv1.ListRunEventsResponse{}
	for {
		out, err := ac.ListRunEvents(ctx, &agentv1.ListRunEventsRequest{Id: id, AfterSeq: int64(len(all.Events)), Limit: 1000})
		if err != nil {
			return err
		}
		all.Events = append(all.Events, out.GetEvents()...)
		if len(out.GetEvents()) < 1000 {
			break
		}
	}
	if textOutput(cmd) {
		r := run.GetRun()
		_, _ = fmt.Fprintf(cmd.ErrWriter, "run %s: %s on %s, %s", r.GetId(), r.GetAgent(), r.GetPeer(), r.GetState())
		if r.GetError() != "" {
			_, _ = fmt.Fprintf(cmd.ErrWriter, ": %s", agent.Printable(r.GetError()))
		}
		_, _ = fmt.Fprintln(cmd.ErrWriter)
	}
	t := newTable(len(all.GetEvents()), "SEQ", "TIME", "KIND", "TEXT")
	for _, e := range all.GetEvents() {
		text := e.GetText()
		if e.GetKind() == "state" {
			text = strings.TrimPrefix(e.GetFrom()+" -> "+e.GetTo(), " -> ")
		}
		t.Add(fmt.Sprint(e.GetSeq()), stamp(e.GetTime()), e.GetKind(), flat(text, 120))
	}
	return printProto(cmd, all.GetEvents(), all, t)
}

// stamp is a time of the run table in local time, "-" when unset.
func stamp(ts *timestamppb.Timestamp) string {
	if ts == nil {
		return "-"
	}
	return ts.AsTime().Local().Format(time.DateTime)
}

// withAgents calls fn with the agent service of the gateway at --listen or at
// protocol.listen, and a context signed in to it when it runs on this machine.
func withAgents(ctx context.Context, cmd *ucli.Command, fn func(context.Context, agentv1.AgentServiceClient) error) error {
	return withGateway(ctx, cmd, agentv1.NewAgentServiceClient, fn)
}

// withGateway dials the gateway (--listen, or protocol.listen), signs in to it as
// signInLocal says, and calls fn with the client that newClient makes for it. A gateway
// that does not answer is told to the person with how to start it.
func withGateway[C any](ctx context.Context, cmd *ucli.Command, newClient func(grpc.ClientConnInterface) C, fn func(context.Context, C) error) error {
	cfg, _ := config.FromContext[Settings](ctx)
	addr := gatewayTarget(cfg, cmd)
	err := callGateway(ctx, cfg, addr, true, "", newClient, fn)
	if status.Code(err) == codes.Unavailable {
		return dialFailed(addr, err)
	}
	return plain(err)
}

// callGateway is the one gateway client: it dials addr, and when signIn is set sends the
// loopback write token and signs in as signInLocal says, then calls fn with the client
// newClient makes for the connection. The error is fn's or the sign-in's as it is, for the
// caller to word.
func callGateway[C any](ctx context.Context, cfg Settings, addr string, signIn bool, writeToken string, newClient func(grpc.ClientConnInterface) C, fn func(context.Context, C) error) error {
	// A loopback gateway with identity off asks a write for its write token; with identity
	// on it is ignored and never forwarded. The token goes on every call of the connection
	// (gatewayConn's interceptors), as it went on every call of the context before. writeToken is the
	// one the caller has (the admin gateway's); a signed-in call to loopback reads its own.
	conn, err := gatewayConn(addr, cfg.Protocol.TLS.CertFile, callWriteToken(cfg, addr, signIn, writeToken))
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if signIn {
		if ctx, err = signInLocal(ctx, cfg, conn, addr); err != nil {
			return err
		}
	}
	return fn(ctx, newClient(conn))
}

// callWriteToken is the write token a connection to addr carries: the caller's own when it
// has one, else, for a signed-in call to a gateway on loopback, this machine's (a gateway
// elsewhere never gets it). These are the rules that sent the token before the interceptor
// did, unchanged.
func callWriteToken(cfg Settings, addr string, signIn bool, own string) string {
	if own != "" || !signIn || !protocol.LoopbackAddr(addr) {
		return own
	}
	t, _ := resolveWriteToken(cfg, false)
	return t
}

// signInLocal signs in at the gateway behind cc with this node's key when addr is on
// this machine, and answers ctx carrying the session. The key signs for a gateway on
// loopback only, so a gateway elsewhere never gets a signature to replay. With identity
// off, or no network set up, ctx goes as it is: a gateway that takes no remote clients
// answers its own machine without a person.
func signInLocal(ctx context.Context, cfg Settings, cc grpc.ClientConnInterface, addr string) (context.Context, error) {
	s, err := localSession(ctx, cfg, cc, addr)
	if err != nil || s == "" {
		return ctx, err
	}
	return metadata.AppendToOutgoingContext(ctx, protocol.SessionHeader, s), nil
}

// localSession is the session secret signInLocal sends, "" when there is none to send
// (a gateway elsewhere, no network key, identity off).
func localSession(ctx context.Context, cfg Settings, cc grpc.ClientConnInterface, addr string) (string, error) {
	s, err := ownerSignIn(cfg, addr, func(k crypto.Signer, self string) (string, error) {
		return identity.SignIn(ctx, cc, k, "", self)
	})
	if errors.Is(err, errNoNodeKey) {
		return "", nil
	}
	return s, err
}

// errNoNodeKey says this node has no network key to sign in with.
var errNoNodeKey = errors.New("no network key: nothing to sign in with")

// ownerSignIn is the one place this node's owner key signs in as the owner of a gateway on
// this machine at addr, through sign (gRPC for localSession, HTTP for ownerSession): the
// key of identity.owner_key_file, else the node's own (ownerKey). It returns "" when
// identity is off or the gateway is elsewhere, errNoNodeKey when there is no key, and any
// other error as it is (NOT_FOUND "no genesis yet" included). A refusal comes with the
// cause the local log gives, when it gives one (explainRefusal).
func ownerSignIn(cfg Settings, addr string, sign func(k crypto.Signer, self string) (string, error)) (string, error) {
	if !protocol.LoopbackAddr(addr) {
		return "", nil
	}
	k, self, err := ownerKey(cfg)
	if err != nil {
		return "", err
	}
	s, refused, err := signInOutcome(sign(k, self))
	if refused {
		err = explainRefusal(cfg, k, err)
	}
	return s, err
}

// signInOutcome is the one reading of a sign-in answer: the session on OK, "" and no error
// when identity is off (FAILED_PRECONDITION or UNIMPLEMENTED), the error as it is when the
// gateway is unavailable, and the error with refused set for any other answer.
func signInOutcome(s string, err error) (session string, refused bool, _ error) {
	switch status.Code(err) {
	case codes.OK:
		return s, false, nil
	case codes.FailedPrecondition, codes.Unimplemented:
		return "", false, nil // identity is off
	case codes.Unavailable:
		return "", false, err
	}
	return "", true, err
}

package cli

import (
	"cmp"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/agenttap"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/mail"
	"github.com/inorbithr/ahto/src/protocol/transcode"
	"github.com/inorbithr/ahto/src/records"
)

// tapRing is how many packets the agent tap keeps: a list's largest page.
const tapRing = 4096

// tapRoutes are the agent tap's routes for these settings: one per provider API the
// agents speak to, at the base URL each agent is set to, and local/<name> for every
// agent whose model is served on this machine.
func tapRoutes(s *agent.Settings) []agenttap.Route {
	routes := []agenttap.Route{
		{Name: "anthropic", Upstream: cmp.Or(s.Claude.BaseURL, agent.AnthropicAPI)},
		{Name: "openai", Upstream: cmp.Or(s.Codex.BaseURL, agent.OpenAIAPI)},
		{Name: "codex", Upstream: agent.ChatGPTAPI},
		{Name: "xai", Upstream: cmp.Or(s.Grok.BaseURL, agent.XAIAPI+"/v1")},
	}
	local := func(name string, c agent.Config) {
		if c.Local() {
			routes = append(routes, agenttap.Route{Name: agenttap.Local + "/" + name, Upstream: c.BaseURL})
		}
	}
	for _, n := range agent.Names {
		local(n, *s.Get(n))
	}
	for _, n := range slices.Sorted(maps.Keys(s.Custom)) {
		local(n, s.Custom[n])
	}
	return routes
}

// tapListen starts the agent tap --tap-listen asks for, or answers nil when it is off
// ("" or "off", or --stdio). The default port may be taken: then the gateway runs without
// the tap and says so; an address asked for by name that does not bind is an error. The
// func stops the tap.
func tapListen(ctx context.Context, cmd *ucli.Command, s *agent.Settings) (*agenttap.Tap, func(), error) {
	addr := cmd.String("tap-listen")
	if addr == "" || addr == "off" || cmd.Bool("stdio") {
		return nil, func() {}, nil
	}
	tctx, cancel := context.WithCancel(ctx)
	tap, err := agenttap.NewTap(tctx, agenttap.NewRing(tapRing), tapRoutes(s), agenttap.Options{Bodies: cmd.Bool("tap-bodies")})
	if err != nil {
		cancel()
		return nil, nil, err
	}
	stop := func() { cancel(); tap.Close() }
	bound, err := tap.Listen(tctx, addr)
	if err != nil {
		stop()
		if !cmd.IsSet("tap-listen") {
			log.Warn().Err(err).Msg("the agent tap is off")
			return nil, func() {}, nil
		}
		return nil, nil, err
	}
	log.Info().Str("addr", "http://"+bound+"/tap/").Msg("agent tap listening")
	return tap, stop, nil
}

// agentTap is `ahto agent tap`: the agent tap's packets as a list, followed as they
// come, or those of one command it runs through the tap (atlas/rfc/0045).
func agentTap() *ucli.Command {
	return &ucli.Command{
		Name:      "tap",
		Usage:     "list or follow your agents' model calls through the agent tap, or run an agent through it",
		ArgsUsage: "[-- command [args...]]",
		Description: "Lists the newest packets, oldest first, then their summary. --follow keeps printing " +
			"packets as they come. With a command, runs it with its model calls sent through the tap " +
			"(claude by ANTHROPIC_BASE_URL, codex by -c openai_base_url, grok by GROK_XAI_API_BASE_URL) and prints its packets on " +
			"stderr while it runs, then their summary. --turn lists one exchange of a session: its request, " +
			"reply and the calls the reply asked for, then its span. --efficiency says how well the agents " +
			"use the tools they are offered.",
		Flags: []ucli.Flag{
			&ucli.BoolFlag{Name: "follow", Aliases: []string{"f"}, Usage: "keep printing packets as they come, until interrupted"},
			&ucli.StringFlag{Name: "agent", Usage: "only this agent's packets"},
			&ucli.StringFlag{Name: "session", Usage: "only this session's packets"},
			&ucli.StringFlag{Name: "name", Usage: "only the packets that name this tool or skill"},
			&ucli.StringFlag{Name: "route", Usage: "with --efficiency, only the packets of this tap route: anthropic, openai, codex, xai or local/<agent>"},
			&ucli.StringSliceFlag{Name: "kind", Usage: "only these kinds: model_request, model_response, tool_call, tool_result, mcp_call, skill_load, hook; repeat for more"},
			&ucli.IntFlag{Name: "limit", Value: 50, Usage: "how many of the newest packets to list, at most 4096"},
			&ucli.Uint64Flag{Name: "turn", Usage: "only this turn of --session, its newest exchange, with its OpenTelemetry span"},
			&ucli.BoolFlag{Name: "backfill", Usage: "read the newest sessions of Claude Code (this directory's project) and Codex from their own files on this machine and add them to the tap, so --efficiency covers sessions that ran without it; takes --agent claude|codex and --session; reads once, never watches"},
			&ucli.IntFlag{Name: "sessions", Value: backfillSessions, Usage: "with --backfill, how many of the newest sessions of each agent to read"},
			&ucli.BoolFlag{Name: "efficiency", Usage: "how well the agents use the tools they are offered: offered, called, unused, definition bytes and the tokens around each call, then each model's and each route's summary"},
			gatewayFlag(""),
			outputFlag(),
		},
		Action: runAgentTap,
	}
}

func runAgentTap(ctx context.Context, cmd *ucli.Command) error {
	f := &debugv1.AgentTrafficFilter{
		Agent: cmd.String("agent"), Session: cmd.String("session"), Name: cmd.String("name"), Kinds: cmd.StringSlice("kind"),
	}
	wrap := cmd.Args().Present()
	if cmd.IsSet("route") && !cmd.Bool("efficiency") {
		return errors.New("--route filters the --efficiency report only")
	}
	if cmd.Bool("backfill") {
		if wrap || cmd.Bool("follow") || cmd.Bool("efficiency") || cmd.IsSet("name") || cmd.IsSet("kind") || cmd.IsSet("turn") {
			return errors.New("--backfill reads session files once: it takes only --agent, --session and --sessions")
		}
		if a := cmd.String("agent"); a != "" && a != "claude" && a != "codex" {
			return fmt.Errorf("--backfill reads claude or codex session files, not %q", a)
		}
		return withGateway(ctx, cmd, debugv1.NewDebugServiceClient, func(ctx context.Context, c debugv1.DebugServiceClient) error {
			return tapBackfill(ctx, cmd, c)
		})
	}
	if cmd.Bool("efficiency") {
		if wrap || cmd.Bool("follow") || cmd.IsSet("name") || cmd.IsSet("kind") || cmd.IsSet("turn") {
			return errors.New("--efficiency reads the whole tap once: it takes only --agent, --session and --route")
		}
		return withGateway(ctx, cmd, debugv1.NewDebugServiceClient, func(ctx context.Context, c debugv1.DebugServiceClient) error {
			return tapEfficiency(ctx, cmd, c)
		})
	}
	if (wrap || cmd.Bool("follow")) && cmd.String("output") == "json" {
		return errors.New("a followed tap prints one packet per line: use -o jsonl, csv or text")
	}
	if cmd.IsSet("turn") {
		if wrap || cmd.Bool("follow") {
			return errors.New("--turn lists one exchange: it takes neither a command nor --follow")
		}
		return withGateway(ctx, cmd, debugv1.NewDebugServiceClient, func(ctx context.Context, c debugv1.DebugServiceClient) error {
			return tapTurn(ctx, cmd, c)
		})
	}
	return withGateway(ctx, cmd, debugv1.NewDebugServiceClient, func(ctx context.Context, c debugv1.DebugServiceClient) error {
		size := int32(min(max(cmd.Int("limit"), 1), tapRing)) //nolint:gosec // bounded
		if wrap {
			size = 1 // only where the tap is and its next seq
		}
		out, err := c.ListAgentTraffic(ctx, &debugv1.ListAgentTrafficRequest{Filter: f, PageSize: size})
		if err != nil {
			return err
		}
		if !out.GetEnabled() {
			return errors.New("the agent tap is off on this gateway; start `ahto serve` with --tap-listen")
		}
		if wrap {
			return tapRun(ctx, cmd, c, f, out)
		}
		pk := slices.Clone(out.GetPackets())
		slices.Reverse(pk) // oldest first, as a follow goes on
		if !cmd.Bool("follow") {
			t := newTable(len(pk), tapHeader...)
			for _, p := range pk {
				t.Add(packetCells(p)...)
			}
			if err := printProto(cmd, pk, out, t); err != nil {
				return err
			}
			if cmd.String("output") == "text" && len(pk) > 0 {
				_, err = fmt.Fprintln(cmd.Writer, summaryLine(out.GetSummary()))
			}
			return err
		}
		p := newTapPrinter(cmd.Writer, cmd.ErrWriter, cmd.String("output"))
		for _, m := range pk {
			if err := p.packet(m); err != nil {
				return err
			}
		}
		return tapWatch(ctx, c, f, out.GetNextSeq(), p)
	})
}

// tapTurn prints one exchange of a session, oldest first, then its span on one line.
func tapTurn(ctx context.Context, cmd *ucli.Command, c debugv1.DebugServiceClient) error {
	out, err := c.GetAgentTurn(ctx, &debugv1.GetAgentTurnRequest{Session: cmd.String("session"), Turn: cmd.Uint64("turn")})
	if err != nil {
		return err
	}
	pk := out.GetPackets()
	t := newTable(len(pk), tapHeader...)
	for _, p := range pk {
		t.Add(packetCells(p)...)
	}
	if err := printProto(cmd, pk, out, t); err != nil {
		return err
	}
	if cmd.String("output") == "text" {
		_, err = fmt.Fprintln(cmd.Writer, spanLine(out.GetSpan()))
	}
	return err
}

// spanLine is s on one line: its name, duration and attributes; or why there is none.
func spanLine(s *debugv1.Span) string {
	if s == nil {
		return "no span yet: the reply has not come"
	}
	var b strings.Builder
	b.WriteString("span ")
	b.WriteString(s.GetSpanId())
	b.WriteString(" · ")
	b.WriteString(s.GetName())
	b.WriteString(" · ")
	b.WriteString(micros(s.GetDurationUs()))
	for _, a := range s.GetAttributes() {
		b.WriteString(" · ")
		b.WriteString(a.GetKey())
		b.WriteByte('=')
		b.WriteString(flat(a.GetValue(), 80))
	}
	return b.String()
}

// tapEfficiency prints a row per tool the agents were offered or called, most offered
// first, then a line per model, a line per route and the summary of all.
func tapEfficiency(ctx context.Context, cmd *ucli.Command, c debugv1.DebugServiceClient) error {
	out, err := c.GetAgentEfficiency(ctx, &debugv1.GetAgentEfficiencyRequest{Agent: cmd.String("agent"), Session: cmd.String("session"), Route: cmd.String("route")})
	if err != nil {
		return err
	}
	rows := out.GetTools()
	t := newTable(len(rows), "NAME", "SERVER", "KIND", "OFFERED", "CALLED", "UNUSED", "DEF BYTES", "TOKENS AROUND",
		"RESULTS", "ERRORS", "P50", "P95", "RETRIES", "LOADED")
	n := func(v int64) string { return strconv.FormatInt(v, 10) }
	for _, r := range rows {
		t.Add(records.Dash(r.GetName()), records.Dash(r.GetMcpServer()), r.GetKind(), n(r.GetOffered()), n(r.GetCalled()),
			n(r.GetOfferedUnused()), n(r.GetDefinitionBytes()), n(r.GetTokensAroundP50()),
			n(r.GetResults()), n(r.GetErrors()), micros(r.GetLatencyP50Us()), micros(r.GetLatencyP95Us()), n(r.GetRetries()), n(r.GetLoaded()))
	}
	if err := printProto(cmd, rows, out, t); err != nil || cmd.String("output") != "text" {
		return err
	}
	var b strings.Builder
	for _, m := range out.GetModels() {
		fmt.Fprintf(&b, "%s: %s\n", m.GetModel(), summaryLine(m.GetSummary()))
	}
	for _, r := range out.GetRoutes() {
		fmt.Fprintf(&b, "route %s: %s\n", r.GetRoute(), summaryLine(r.GetSummary()))
	}
	fmt.Fprintf(&b, "all, seq %d to %d: %s\n", out.GetFromSeq(), out.GetToSeq(), summaryLine(out.GetSummary()))
	if k := out.GetCutRequests(); k > 0 {
		fmt.Fprintf(&b, "%d requests offered more tools than the tap keeps: their counts are low\n", k)
	}
	if k := out.GetUnmatchedResults(); k > 0 {
		fmt.Fprintf(&b, "%d tool results matched no call in the window\n", k)
	}
	if out.GetRowsCut() {
		b.WriteString("more tools, models or routes than a report gives: the rarest are left out\n")
	}
	_, err = io.WriteString(cmd.Writer, b.String())
	return err
}

// tapRun runs the command of cmd's arguments with its model calls through the tap that
// out names, prints its packets on stderr while it runs and their summary after, and
// exits with its exit code.
func tapRun(ctx context.Context, cmd *ucli.Command, c debugv1.DebugServiceClient, f *debugv1.AgentTrafficFilter, out *debugv1.ListAgentTrafficResponse) error {
	if out.GetAddr() == "" {
		return errors.New("the agent tap has no listener; start `ahto serve` with --tap-listen")
	}
	cfg, _ := config.FromContext[Settings](ctx)
	args, env := tapCommand(out.GetAddr(), cmd.Args().Slice(), cfg.Agents.Codex.Auth)
	env = append(env, claudeOTel(out.GetOtlpAddress(), args, os.Getenv)...)
	args = codexOTel(out.GetOtlpAddress(), args, codexConfig)
	p := newTapPrinter(cmd.ErrWriter, cmd.ErrWriter, cmd.String("output"))
	wctx, stop := context.WithCancel(ctx)
	defer stop()
	watched := make(chan error, 1)
	go func() { watched <- tapWatch(wctx, c, f, out.GetNextSeq(), p) }()

	child := exec.CommandContext(ctx, args[0], args[1:]...) //nolint:gosec // the person's own command
	child.Stdin, child.Stdout, child.Stderr = cmd.Root().Reader, cmd.Writer, p
	child.Env = append(mail.StripSecret(os.Environ()), env...)
	runErr := child.Run()

	// The tap records a packet after its reply, and a stream sends a summary at most
	// once a second: wait for the last ones briefly.
	p.settle(tapGrace, tapSummaryWait)
	stop()
	werr := <-watched
	if s := p.lastSummary(); s != nil && cmd.String("output") == "text" {
		_, _ = fmt.Fprintln(cmd.ErrWriter, summaryLine(s))
	}
	if ee := (*exec.ExitError)(nil); errors.As(runErr, &ee) {
		return ucli.Exit("", max(ee.ExitCode(), 1))
	}
	return cmp.Or(runErr, werr)
}

const (
	tapGrace       = 250 * time.Millisecond  // for the packets of the last reply
	tapSummaryWait = 1250 * time.Millisecond // for the summary after them
)

// tapURL is the base URL the agent named sends its model calls to through the tap at
// addr, or "" when the tap has no route for it. claude reads ANTHROPIC_BASE_URL. codex
// takes openai_base_url and sends <base>/responses and <base>/models: at the ChatGPT
// backend when it signs in with a subscription, at the API with a key. grok reads
// GROK_XAI_API_BASE_URL, which stands for xAI's /v1: the tap's xai route ends there.
func tapURL(addr, name, codexAuth string) string {
	base := "http://" + addr + "/tap/"
	switch name {
	case "claude":
		return base + "anthropic"
	case "grok":
		return base + "xai"
	case "codex":
		if codexAuth == agent.AuthAPIKey {
			return base + "openai/v1"
		}
		return base + "codex/codex"
	}
	return ""
}

// tapHookURL is where Claude Code posts its tool hooks to the tap at addr.
func tapHookURL(addr string) string {
	return "http://" + addr + "/tap/" + agenttap.HooksRoute + "/claude"
}

// isTapURL says whether a base URL is one the tap gives (tapURL) at a loopback address:
// plain http to this machine, its path under /tap/. A proxy of the person's own, even with
// /tap/ in its path, is not.
func isTapURL(v string) bool {
	u, err := url.Parse(v)
	if err != nil || u.Scheme != "http" || u.User != nil || !strings.HasPrefix(u.Path, "/tap/") {
		return false
	}
	h := u.Hostname()
	if h == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(h)
	return err == nil && ip.IsLoopback()
}

// tapCommand is args with the model calls of the agent it starts sent through the tap
// at addr, and the environment to add: codex takes its base URL on its command line, the
// others from the environment.
func tapCommand(addr string, args []string, codexAuth string) ([]string, []string) {
	env := []string{"ANTHROPIC_BASE_URL=" + tapURL(addr, "claude", ""), "GROK_XAI_API_BASE_URL=" + tapURL(addr, "grok", "")}
	if filepath.Base(args[0]) == "codex" {
		args = append([]string{args[0], "-c", "openai_base_url=" + agent.TOMLString(tapURL(addr, "codex", codexAuth))}, args[1:]...)
	}
	return args, env
}

// claudeOTel is the environment that has the Claude Code that args starts send its own
// OpenTelemetry log events to the loopback receiver at otlp, which makes its hook runs, MCP
// server connections, tool results and skill loads tap packets
// (code.claude.com/docs/en/monitoring-usage, checked 2026-12-06). It is nothing for another
// command, with the receiver off, or when the person chose a logs exporter or an OTLP
// endpoint of their own. It sets none of the opt-ins that add prompts, replies, tool
// details or request bodies to the events.
func claudeOTel(otlp string, args []string, getenv func(string) string) []string {
	if otlp == "" || filepath.Base(args[0]) != "claude" {
		return nil
	}
	for _, k := range []string{"OTEL_LOGS_EXPORTER", "OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT"} {
		if getenv(k) != "" {
			return nil
		}
	}
	env := []string{
		"CLAUDE_CODE_ENABLE_TELEMETRY=1",
		"OTEL_LOGS_EXPORTER=otlp",
		"OTEL_EXPORTER_OTLP_LOGS_PROTOCOL=http/protobuf",
		"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT=http://" + otlp + "/v1/logs",
		"OTEL_LOGS_EXPORT_INTERVAL=1000", // the default is 5 s: too slow to watch live
	}
	if getenv("OTEL_METRICS_EXPORTER") == "" {
		env = append(env, "OTEL_METRICS_EXPORTER=none")
	}
	return env
}

// codexOTel is args with the Codex it starts sending its own trace and log exports to the
// loopback receiver at otlp, which makes its codex.tool_result events (traces) and its
// codex.skill_invocation events (logs, the only place Codex reports them) tap packets
// (openai/codex, docs/config.md "otel", checked 2026-12-06). It is args unchanged for
// another command, with the receiver off, or when the person set an otel key on the
// command line or an exporter (trace_exporter or exporter) in Codex's config, which config
// reads. It sets none of Codex's content opt-ins (log_user_prompt and the like).
func codexOTel(otlp string, args []string, config func() []byte) []string {
	if otlp == "" || filepath.Base(args[0]) != "codex" {
		return args
	}
	for i, a := range args[1:] {
		for _, f := range []string{"-c", "--config"} {
			v, ok := strings.CutPrefix(a, f+"=")
			if !ok && a == f && i+2 < len(args) {
				v, ok = args[i+2], true
			}
			if ok && strings.HasPrefix(strings.TrimSpace(v), "otel") {
				return args
			}
		}
	}
	var c struct {
		OTel map[string]any `toml:"otel"`
	}
	if b := config(); b != nil && (toml.Unmarshal(b, &c) != nil || c.OTel["trace_exporter"] != nil || c.OTel["exporter"] != nil) {
		return args // an exporter of their own, or a config ahto cannot read: leave it
	}
	exporter := func(key, path string) string {
		return "otel." + key + "={otlp-http={endpoint=" + agent.TOMLString("http://"+otlp+path) + `,protocol="binary"}}`
	}
	return append([]string{args[0], "-c", exporter("trace_exporter", "/v1/traces"), "-c", exporter("exporter", "/v1/logs")}, args[1:]...)
}

// codexConfig is Codex's config.toml, in CODEX_HOME or ~/.codex, or nil when there is
// none to read.
func codexConfig() []byte {
	dir := os.Getenv("CODEX_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil
		}
		dir = filepath.Join(home, ".codex")
	}
	b, err := os.ReadFile(filepath.Join(dir, "config.toml")) //nolint:gosec // the person's own agent config
	if err != nil {
		return nil
	}
	return b
}

// tapListenFlag is the tap's address: where ahto serve runs it, and where ahto setup
// points the agents.
func tapListenFlag() *ucli.StringFlag {
	return &ucli.StringFlag{Name: "tap-listen", Value: agenttap.DefaultListen, Sources: ucli.EnvVars(EnvPrefix + "TAP_LISTEN"), Usage: "loopback host:port of the agent tap, which passes an agent's model calls through /tap/<provider>/ (anthropic, openai, codex, xai, local/<agent>) and shows them in the debugger; \"off\" turns it off. Never in public mode or with protocol.allow_remote"}
}

// tapWatch prints the packets from seq from on until ctx ends or the stream does.
func tapWatch(ctx context.Context, c debugv1.DebugServiceClient, f *debugv1.AgentTrafficFilter, from uint64, p *tapPrinter) error {
	st, err := c.WatchAgentTraffic(ctx, &debugv1.WatchAgentTrafficRequest{Filter: f, FromSeq: from})
	for err == nil {
		var m *debugv1.WatchAgentTrafficResponse
		if m, err = st.Recv(); err != nil {
			break
		}
		if d := m.GetDropped(); d > 0 {
			p.note(fmt.Sprintf("%d packets were missed: the tap kept newer ones before they were read", d))
		}
		switch {
		case m.GetPacket() != nil:
			err = p.packet(m.GetPacket())
		case m.GetSummary() != nil:
			p.summary(m.GetSummary())
		}
	}
	if errors.Is(err, io.EOF) || ctx.Err() != nil || status.Code(err) == codes.Canceled {
		err = nil // the stream ended or the caller stopped it
	}
	return err
}

// tapHeader is the columns of a packet row.
var tapHeader = []string{"TIME", "AGENT", "KIND", "MODEL", "NAME", "STATUS", "IN", "OUT", "TTFT", "LATENCY", "ERROR"}

// tapWidths are the text widths of a followed row's columns, the last unpadded.
var tapWidths = []int{12, 10, 14, 22, 24, 6, 7, 7, 8, 8, 0}

// packetCells is p as the cells of tapHeader; what an agent or a peer sent is flattened.
func packetCells(p *debugv1.AgentPacket) []string {
	at := "-"
	if p.GetTime() != nil {
		at = p.GetTime().AsTime().Local().Format("15:04:05.000")
	}
	name := p.GetName()
	if s := p.GetMcpServer(); s != "" {
		name = s + "/" + name
	}
	num := func(n int64) string {
		if n == 0 {
			return "-"
		}
		return strconv.FormatInt(n, 10)
	}
	return []string{
		at, records.Dash(flat(p.GetAgent(), 10)), p.GetKind(), records.Dash(flat(p.GetModel(), 22)),
		records.Dash(flat(name, 24)), num(int64(p.GetStatus())), num(p.GetInputTokens()), num(p.GetOutputTokens()),
		micros(p.GetTtftUs()), micros(p.GetLatencyUs()), records.Dash(flat(p.GetError(), 80)),
	}
}

// micros is a duration in microseconds, short: µs, ms or s; "-" when 0.
func micros(us int64) string {
	switch {
	case us <= 0:
		return "-"
	case us < 1000:
		return strconv.FormatInt(us, 10) + "µs"
	case us < 1e6:
		return strconv.FormatFloat(float64(us)/1e3, 'f', 1, 64) + "ms"
	}
	return strconv.FormatFloat(float64(us)/1e6, 'f', 2, 64) + "s"
}

// summaryLine is s on one line: replies and errors, latency and time to first token
// percentiles, tokens and tool calls.
func summaryLine(s *debugv1.AgentTrafficSummary) string {
	return fmt.Sprintf("%d replies, %d errors · latency p50 %s p95 %s p99 %s · ttft p50 %s p95 %s p99 %s · "+
		"tokens in %d out %d cache read %d write %d · %d tool calls",
		s.GetReplies(), s.GetErrors(),
		micros(s.GetLatencyP50Us()), micros(s.GetLatencyP95Us()), micros(s.GetLatencyP99Us()),
		micros(s.GetTtftP50Us()), micros(s.GetTtftP95Us()), micros(s.GetTtftP99Us()),
		s.GetInputTokens(), s.GetOutputTokens(), s.GetCacheReadTokens(), s.GetCacheWriteTokens(), s.GetToolCalls())
}

// tapPrinter prints packets one per line as they come, in text, csv or jsonl, with its
// notes on a second writer. It is also the io.Writer a wrapped command's stderr goes
// through, so their lines do not interleave.
type tapPrinter struct {
	mu      sync.Mutex
	w, errw io.Writer
	format  string
	csv     *csv.Writer
	head    bool // the header is out
	sum     *debugv1.AgentTrafficSummary
	seen    bool          // a packet came
	settled bool          // no packet came since the last summary
	sumc    chan struct{} // a summary came
}

func newTapPrinter(w, errw io.Writer, format string) *tapPrinter {
	return &tapPrinter{w: w, errw: errw, format: format, csv: csv.NewWriter(w), settled: true, sumc: make(chan struct{}, 1)}
}

func (p *tapPrinter) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.w.Write(b)
}

func (p *tapPrinter) packet(m *debugv1.AgentPacket) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seen, p.settled = true, false
	switch p.format {
	case "jsonl":
		raw, err := transcode.MarshalOptions(false).Marshal(m)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(p.w, "%s\n", raw)
		return err
	case "csv":
		if !p.head {
			p.head = true
			_ = p.csv.Write(tapHeader)
		}
		_ = p.csv.Write(packetCells(m))
		p.csv.Flush()
		return p.csv.Error()
	}
	var b strings.Builder
	row := func(cells []string) {
		for i, c := range cells {
			if tapWidths[i] == 0 {
				b.WriteString(c)
				continue
			}
			fmt.Fprintf(&b, "%-*s  ", tapWidths[i], c)
		}
		b.WriteString("\n")
	}
	if !p.head {
		p.head = true
		row(tapHeader)
	}
	row(packetCells(m))
	_, err := io.WriteString(p.w, b.String())
	return err
}

func (p *tapPrinter) summary(s *debugv1.AgentTrafficSummary) {
	p.mu.Lock()
	p.sum, p.settled = s, true
	p.mu.Unlock()
	select {
	case p.sumc <- struct{}{}:
	default:
	}
}

func (p *tapPrinter) lastSummary() *debugv1.AgentTrafficSummary {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.seen {
		return nil
	}
	return p.sum
}

func (p *tapPrinter) note(s string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, _ = fmt.Fprintln(p.errw, "ahto agent tap: "+s)
}

// settle waits grace for the last packets, then up to wait more for a summary after them.
func (p *tapPrinter) settle(grace, wait time.Duration) {
	time.Sleep(grace)
	t := time.NewTimer(wait)
	defer t.Stop()
	for {
		p.mu.Lock()
		done := p.settled
		p.mu.Unlock()
		if done {
			return
		}
		select {
		case <-p.sumc:
		case <-t.C:
			return
		}
	}
}

// Package agent runs coding agents behind one contract. A CLI agent (Claude, Codex) runs
// its own command line on the user's subscription or a key; an API agent (Grok, Mistral,
// Ollama, DeepSeek and the custom ones) talks to an Anthropic-compatible API through the
// claude CLI, or to an OpenAI-style chat API that calls MCP tools. Every agent streams the
// same events. See atlas/rfc/0016.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/inorbithr/ahto/src/internal/redact"
	"time"
	"unicode/utf8"

	"github.com/inorbithr/ahto/src/runs"
)

// Agent is one coding agent.
type Agent interface {
	// Info says what the agent is, from its settings alone.
	Info() Info
	// Check says whether a run could start now, and why not.
	Check(ctx context.Context) Status
	// Run starts a task. The channel carries the run's events and ends with exactly one
	// EventDone, after an EventError if the run failed; then it closes. Cancelling ctx
	// stops the run.
	Run(ctx context.Context, t Task) (<-chan Event, error)
}

// Kinds of agent.
const (
	// KindCLI is claude or codex on a subscription or a key.
	KindCLI = "cli"
	// KindChat is a built-in API agent (grok, mistral, ollama, deepseek), whichever its
	// protocol.
	KindChat = "chat"
	// KindCustom is an API agent a person added under agents.custom.
	KindCustom = "custom"
)

// Ways of signing in. An agent uses exactly one, never a fallback to another.
const (
	AuthSubscription = "subscription"
	AuthAPIKey       = "api_key"
	AuthNone         = "none"
)

// Sandboxes of a CLI agent.
const (
	SandboxReadOnly       = "read_only"
	SandboxWorkspaceWrite = "workspace_write"
)

// Info describes an agent.
type Info struct {
	Name    string
	Kind    string
	Auth    string
	Model   string // the default model of a run
	Sandbox string
	Enabled bool
	// AskModel is the default model of an ask; empty uses Model. Models are the
	// models the agent may use; empty allows Model alone.
	AskModel string
	Models   []string
	// Timeout bounds one run of the agent (0 is DefaultTimeout).
	Timeout time.Duration
}

// allowed are the models the agent may use.
func (i Info) allowed() []string {
	return Config{Model: i.Model, Models: i.Models}.allowedModels()
}

// ResolveModel is the model of a job of that kind and whether it is allowed: see
// Config.ResolveModel, which it shares.
func (i Info) ResolveModel(job, requested string) (string, bool) {
	return Config{Model: i.Model, AskModel: i.AskModel, Models: i.Models}.ResolveModel(job, requested)
}

// Status says whether an agent can run.
type Status struct {
	Ready   bool
	Reason  string // why not, when not ready
	Version string // the CLI's version, or the API's base URL
}

// Task is one prompt for an agent.
type Task struct {
	Prompt   string
	Model    string // empty: the agent's default model for Job
	Job      string // JobAsk or JobRun; empty is JobRun. Picks the default model
	Dir      string // the folder the agent works in; empty: a new empty folder
	System   string // extra system prompt
	MaxTurns int    // tool rounds; 0 means DefaultMaxTurns for a chat agent and no limit for claude
	// EditPaths are the paths a run on a peer declared it would change; a patch that
	// changes others is recorded as refused (RunEventRefusedPaths). Empty declares nothing.
	EditPaths []string

	// The fields below shape a claude run; other agents ignore them.
	Tools    []string // built-in tools it may use: nil keeps the CLI's set, empty means none
	Allow    []string // tools (or patterns such as "Bash(git log:*)") allowed without asking
	Deny     []string // tools it may not use, built-in or MCP ("mcp__ahto__task_add_task")
	Isolated bool     // load no user, project or local settings: no CLAUDE.md, hooks or plugins
	// ProjectOnly loads the project's settings and skills (Dir's .claude and CLAUDE.md) and
	// nothing of the user's: no user hooks, plugins or memory. Isolated wins over it.
	ProjectOnly bool
	// OnInit, when set, is called by a claude run with the apiKeySource of the stream's
	// init line ("none" for a login, else where an API key came from), as soon as it
	// arrives. It runs on the run's reader: it must not block.
	OnInit func(apiKeySource string)
	// Sandboxed runs the claude CLI's Bash in its OS sandbox: writes only to Dir and the
	// temp folder, no network, and no unsandboxed escape. Bash then runs without asking;
	// Allow and Deny still decide every other tool.
	Sandboxed bool
	// BudgetUSD is the most dollars the run may spend; claude stops it past that. Zero is
	// no limit.
	BudgetUSD float64
}

// DefaultMaxTurns bounds the tool rounds of a chat agent.
const DefaultMaxTurns = 8

// Kinds of event.
const (
	EventText       = "text"        // a finished piece of the answer
	EventDelta      = "delta"       // a streamed fragment of the answer (chat agents)
	EventToolCall   = "tool_call"   // the agent called a tool
	EventToolResult = "tool_result" // the tool answered
	EventUsage      = "usage"       // tokens and cost so far
	EventError      = "error"       // the run failed
	EventDone       = "done"        // the run ended; Text holds the final answer
	// EventCancelled says the run was stopped on request (CancelRun); Text is why. It comes
	// after the patch event, if any, and before EventDone.
	EventCancelled = "cancelled"
	// EventPatch is what a run in a sandbox changed (Patch), sent once, before
	// EventDone, by a run dispatched to a peer (RFC 0030).
	EventPatch = runs.KindPatch
	// EventState says where the run is before the agent has said anything (State). Run
	// sends it first, with the run's id; it is not an event of the run table, and Ask
	// leaves it out. It shares its name with runs.KindState, the kind of the run table's
	// event for a state transition; the two are different things (a stream message here, a
	// stored row there) that happen to read "state".
	EventState = runs.KindState
)

// Event is one thing that happened in a run.
type Event struct {
	Kind  string
	Text  string
	Tool  *ToolCall
	Usage *Usage
	Time  time.Time
	// ExitCode is set on the done event of an agent that runs a program: the
	// program's exit status. It is nil when no program ran or it did not exit.
	ExitCode *int
	// Patch is set on an EventPatch.
	Patch *Patch
	// State is set on an EventState.
	State *State
	// Seq is the event's position in the run table, set on the events the table keeps.
	Seq int64
}

// State is what an EventState says (RFC 0030): the run's state and how far its start has
// got. The state is empty when the server keeps no run table.
type State struct {
	State     string
	Phase     string // starting, then accepted once a peer took the run
	Peer      string // the peer the run goes to; "" for a run here
	Model     string
	PeerRunID string // the run's id in the peer's own table, once it took the run
}

// Patch is what a run in a sandbox changed: the summary the run table keeps
// (runs.Patch: the files, the commands the agent ran, the hosts its sandbox reached and
// the hash of the diff), and the diff against the commit it started from.
type Patch struct {
	runs.Patch
	// Diff is the diff as git diff --binary writes it; nil when Truncated.
	Diff []byte
	// Partial is set when the run was stopped by CancelRun: the diff is what the agent had
	// written then, and may hold a half-written file.
	Partial bool
}

// ToolCall is a tool the agent called, and its answer once it came.
type ToolCall struct {
	ID      string
	Name    string
	Input   json.RawMessage
	Output  string
	IsError bool
}

// Usage counts what a run spent.
type Usage struct {
	InputTokens  int64
	OutputTokens int64
	CachedTokens int64
	CostUSD      float64
	Turns        int
	// Final is true on the end-of-run total and false on a running total: a later usage
	// event replaces an earlier one.
	Final bool
	// CostKnown is false when CostUSD is 0 because the CLI gave no price or the tokens were
	// not Anthropic's.
	CostKnown bool
}

// Errors of the package.
var (
	ErrDisabled = errors.New("agent: disabled")
	ErrUnknown  = errors.New("agent: no such agent")
	ErrNotReady = errors.New("agent: not ready")
)

// Result is a whole run, collected.
type Result struct {
	Text   string
	Usage  Usage
	Events []Event
}

// Collect reads a run to its end. The error is the run's error event, if any.
func Collect(ctx context.Context, ch <-chan Event) (Result, error) {
	var r Result
	var runErr error
	for {
		select {
		case <-ctx.Done():
			return r, ctx.Err()
		case e, ok := <-ch:
			if !ok {
				return r, runErr
			}
			r.Events = append(r.Events, e)
			switch e.Kind {
			case EventUsage:
				if e.Usage != nil {
					r.Usage = *e.Usage
				}
			case EventError:
				runErr = errors.New(e.Text)
			case EventDone:
				r.Text = e.Text
			}
		}
	}
}

// emitter sends a run's events and stops when the run is cancelled.
type emitter struct {
	ctx context.Context
	ch  chan Event
	// secrets are the agent's configured values; none reaches an event (redact.Values).
	secrets []string
	// held is the end of the answer streamed so far, kept back until the next delta
	// shows it is not the start of a secret split across two deltas.
	held string
	// reach is the longest text Values masks (redact.Reach): a delta is held back by one less.
	reach int
}

func newEmitter(ctx context.Context, secrets ...string) *emitter {
	return &emitter{ctx: ctx, ch: make(chan Event, 64), secrets: redact.Longest(secrets), reach: redact.Reach(secrets)}
}

// agentSecrets are the values an agent holds that no text it returns may carry: its key,
// the MCP servers' header and env values, and extra (a run's proxy token).
func agentSecrets(cfg Config, mcp map[string]MCPServer, extra ...string) []string {
	out := append([]string{cfg.APIKey}, extra...)
	for _, s := range mcp {
		for _, v := range s.Headers {
			out = append(out, v)
		}
		for _, v := range s.Env {
			out = append(out, v)
		}
	}
	return out
}

// clean masks the secrets in the text of ev, and in its tool's input and output. The
// tool is copied: the caller keeps the original.
func (e *emitter) clean(ev Event) Event {
	ev.Text = redact.Values(ev.Text, e.secrets)
	if t := ev.Tool; t != nil {
		c := *t
		c.Output = redact.Values(c.Output, e.secrets)
		if len(c.Input) > 0 {
			if in := redact.Values(string(c.Input), e.secrets); in != string(c.Input) {
				c.Input = scrubbedJSON(in)
			}
		}
		ev.Tool = &c
	}
	return ev
}

// flush sends the held end of the answer as a delta.
func (e *emitter) flush() bool {
	if e.held == "" {
		return true
	}
	h := e.held
	e.held = ""
	return e.put(Event{Kind: EventDelta, Text: h})
}

// keep is the part of a delta text to send now: all but the last bytes that could begin
// a secret, held until the next delta. It cuts on a character boundary.
func (e *emitter) keep(text string) (send string) {
	hold := e.reach - 1
	if len(e.secrets) == 0 || hold < 1 {
		return text
	}
	cut := len(text) - hold
	if cut <= 0 {
		e.held = text
		return ""
	}
	for cut > 0 && !utf8.RuneStart(text[cut]) { // cut < len(text): hold >= 1
		cut--
	}
	e.held = text[cut:]
	return text[:cut]
}

// send delivers one event; false once nobody listens any more.
func (e *emitter) send(ev Event) bool {
	if ev.Kind == EventDelta {
		ev.Text = redact.Values(e.held+ev.Text, e.secrets)
		e.held = ""
		if ev.Text = e.keep(ev.Text); ev.Text == "" {
			return true
		}
		return e.put(ev)
	}
	if !e.flush() {
		return false
	}
	return e.put(e.clean(ev))
}

// put delivers one event as it is.
func (e *emitter) put(ev Event) bool {
	if ev.Time.IsZero() {
		ev.Time = time.Now()
	}
	select {
	case e.ch <- ev:
		return true
	case <-e.ctx.Done():
		return false
	}
}

// finish sends the error, if any, and the one done event, then closes the channel. The
// done event is sent even after a cancel when there is room, so a reader sees the end.
// code is the program's exit status, or nil.
func (e *emitter) finish(text string, err error, code *int) {
	defer close(e.ch)
	e.flush()
	now := time.Now()
	if err != nil {
		ev := Event{Kind: EventError, Text: redact.Values(err.Error(), e.secrets), Time: now}
		select {
		case e.ch <- ev:
		default:
			if !e.send(ev) {
				return
			}
		}
	}
	done := Event{Kind: EventDone, Text: redact.Values(text, e.secrets), Time: now, ExitCode: code}
	select {
	case e.ch <- done:
	default:
		e.send(done)
	}
}

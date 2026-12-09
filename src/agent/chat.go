package agent

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/inorbithr/ahto/src/internal/redact"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/agenttap"
)

// chatAgent talks to an OpenAI-style /chat/completions API with streaming and tool calls.
// Grok (xAI), Mistral, Ollama and the agents with protocol openai speak it; quirks holds
// where they differ.
type chatAgent struct {
	name    string
	kind    string // KindChat when empty
	cfg     Config
	mcp     map[string]MCPServer
	on      bool
	http    *http.Client
	version string // ahto's version, told to the MCP servers
	quirks  chatQuirks
}

// chatQuirks are where the chat APIs differ.
type chatQuirks struct {
	// noUsageOption: the API refuses stream_options; it sends usage on its own.
	noUsageOption bool
	// listsModel: the API lists every model it can run, so Check can tell a model that
	// is missing (Ollama: not pulled yet).
	listsModel bool
}

var quirks = map[string]chatQuirks{
	Mistral: {noUsageOption: true},
	Ollama:  {listsModel: true},
}

func newChat(name string, cfg Config, mcp map[string]MCPServer, on bool, client *http.Client, version string) *chatAgent {
	if client == nil {
		client = http.DefaultClient
	}
	return &chatAgent{name: name, cfg: cfg, mcp: mcp, on: on, http: client, version: version, quirks: quirks[name]}
}

func (a *chatAgent) Info() Info {
	return Info{Name: a.name, Kind: cmp.Or(a.kind, KindChat), Auth: a.cfg.Auth, Model: a.cfg.Model, Enabled: a.on, AskModel: a.cfg.AskModel, Models: a.cfg.Models}
}

func (a *chatAgent) Check(ctx context.Context) Status {
	if a.cfg.Auth == AuthAPIKey && a.cfg.APIKey == "" {
		return Status{Reason: fmt.Sprintf("auth is api_key but agents.%s.api_key is empty", settingKey(a.name, a.kind))}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := a.do(ctx, http.MethodGet, "/models", nil)
	if err != nil {
		return Status{Reason: redact.Values(err.Error(), a.secrets())}
	}
	defer func() { _ = resp.Body.Close() }()
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&list); err != nil {
		return Status{Reason: fmt.Sprintf("%s: reading the model list: %v", a.name, err)}
	}
	if a.quirks.listsModel && !slices.ContainsFunc(list.Data, func(m struct {
		ID string `json:"id"`
	}) bool {
		return m.ID == a.cfg.Model
	}) {
		return Status{Reason: fmt.Sprintf("model %s is not on the server; pull it first", a.cfg.Model)}
	}
	if a.quirks.listsModel {
		if r := a.noTools(ctx); r != "" {
			return Status{Reason: r}
		}
	}
	return Status{Ready: true, Version: a.cfg.BaseURL}
}

// noTools asks Ollama (/api/show, beside the /v1 API) what the model can do. It returns a
// reason when the model lists capabilities without "tools": it would write a tool call as
// text and the run would end with that text. An older server that lists none, or any
// failure, gives "" (the model is not blamed on a guess).
func (a *chatAgent) noTools(ctx context.Context) string {
	b, err := json.Marshal(map[string]string{"model": a.cfg.Model})
	if err != nil {
		return ""
	}
	u := strings.TrimSuffix(strings.TrimSuffix(a.cfg.BaseURL, "/"), "/v1") + "/api/show"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(b))
	if err != nil {
		return ""
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.http.Do(req)
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()
	var show struct {
		Capabilities []string `json:"capabilities"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&show) != nil {
		return ""
	}
	if len(show.Capabilities) == 0 || slices.Contains(show.Capabilities, "tools") {
		return ""
	}
	return fmt.Sprintf("model %s has no tool calling (capabilities: %s), so MCP tools would never run; use a model with the tools capability, such as %s",
		a.cfg.Model, strings.Join(show.Capabilities, ", "), OllamaDefault)
}

// secrets are the values this agent holds that no text it returns may carry: its key
// and the header values and env of its MCP servers.
func (a *chatAgent) secrets() []string {
	out := []string{a.cfg.APIKey}
	for _, s := range a.mcp {
		for _, v := range s.Headers {
			out = append(out, v)
		}
		for _, v := range s.Env {
			out = append(out, v)
		}
	}
	return out
}

// do sends one request to the API. A status other than 200 is an error with the API's
// own message; the key never appears in it.
func (a *chatAgent) do(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(a.cfg.BaseURL, "/")+path, r)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if a.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+a.cfg.APIKey)
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", a.name, err)
	}
	if resp.StatusCode != http.StatusOK {
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return nil, fmt.Errorf("%s: %s%s", a.name, resp.Status, apiMessage(b))
	}
	return resp, nil
}

// apiMessage finds the message in an API's error body.
func apiMessage(b []byte) string {
	var e struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
		Detail  json.RawMessage `json:"detail"`
	}
	msg := ""
	if json.Unmarshal(b, &e) == nil {
		var inner struct {
			Message string `json:"message"`
		}
		var s string
		switch {
		case json.Unmarshal(e.Error, &inner) == nil && inner.Message != "":
			msg = inner.Message
		case json.Unmarshal(e.Error, &s) == nil && s != "":
			msg = s
		case e.Message != "":
			msg = e.Message
		case len(e.Detail) > 0:
			msg = string(e.Detail)
		}
	} else {
		msg = strings.TrimSpace(string(b))
	}
	if msg == "" {
		return ""
	}
	return ": " + msg
}

// The wire types of /chat/completions.
type (
	chatMessage struct {
		Role       string         `json:"role"`
		Content    string         `json:"content"`
		ToolCalls  []chatToolCall `json:"tool_calls,omitempty"`
		ToolCallID string         `json:"tool_call_id,omitempty"`
		Name       string         `json:"name,omitempty"`
	}
	chatToolCall struct {
		Index    *int   `json:"index,omitempty"`
		ID       string `json:"id,omitempty"`
		Type     string `json:"type,omitempty"`
		Function struct {
			Name      string `json:"name,omitempty"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	}
	chatTool struct {
		Type     string `json:"type"`
		Function struct {
			Name        string          `json:"name"`
			Description string          `json:"description,omitempty"`
			Parameters  json.RawMessage `json:"parameters"`
		} `json:"function"`
	}
	chatRequest struct {
		Model         string        `json:"model"`
		Messages      []chatMessage `json:"messages"`
		Tools         []chatTool    `json:"tools,omitempty"`
		Stream        bool          `json:"stream"`
		StreamOptions *struct {
			IncludeUsage bool `json:"include_usage"`
		} `json:"stream_options,omitempty"`
	}
	chatChunk struct {
		Choices []struct {
			Delta struct {
				Content   string         `json:"content"`
				ToolCalls []chatToolCall `json:"tool_calls"`
			} `json:"delta"`
		} `json:"choices"`
		Error json.RawMessage `json:"error"`
	}
)

func (a *chatAgent) Run(ctx context.Context, t Task) (<-chan Event, error) {
	if !a.on {
		return nil, ErrDisabled
	}
	if a.cfg.Auth == AuthAPIKey && a.cfg.APIKey == "" {
		return nil, fmt.Errorf("%w: agents.%s.api_key is empty", ErrNotReady, settingKey(a.name, a.kind))
	}
	em := newEmitter(ctx, a.secrets()...)
	go func() {
		timeout := a.cfg.Timeout
		if timeout <= 0 {
			timeout = DefaultTimeout
		}
		runCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		text, err := a.loop(runCtx, t, em)
		switch {
		case errors.Is(runCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil:
			err = timeoutError(settingKey(a.name, a.kind), timeout)
		case ctx.Err() != nil:
			err = ctx.Err()
		}
		if err != nil {
			text = ""
		}
		em.finish(text, err, nil)
	}()
	return em.ch, nil
}

// errStopped means the listener went away; the run ends without another event.
var errStopped = errors.New("agent: stopped")

// loop asks the model, runs the tools it calls and asks again, until it answers without
// a tool call or MaxTurns rounds are used.
func (a *chatAgent) loop(ctx context.Context, t Task, em *emitter) (string, error) {
	var tools []chatTool
	var tb *toolbox
	if len(a.mcp) > 0 {
		var err error
		if tb, err = openTools(ctx, a.mcp, a.version); err != nil {
			return "", err
		}
		defer func() { _ = tb.Close() }()
		for _, tl := range tb.tools {
			ct := chatTool{Type: "function"}
			ct.Function.Name, ct.Function.Description, ct.Function.Parameters = tl.name, tl.desc, tl.schema
			tools = append(tools, ct)
		}
	}
	var msgs []chatMessage
	if t.System != "" {
		msgs = append(msgs, chatMessage{Role: "system", Content: t.System})
	}
	msgs = append(msgs, chatMessage{Role: "user", Content: t.Prompt})
	model := cmp.Or(t.Model, a.cfg.DefaultModel(t.Job))
	maxTurns := t.MaxTurns
	if maxTurns <= 0 {
		maxTurns = DefaultMaxTurns
	}
	var usage Usage
	for turn := 1; ; turn++ {
		req := chatRequest{Model: model, Messages: msgs, Tools: tools, Stream: true}
		if !a.quirks.noUsageOption {
			req.StreamOptions = &struct {
				IncludeUsage bool `json:"include_usage"`
			}{true}
		}
		msg, err := a.turn(ctx, req, &usage, em)
		usage.Turns = turn
		if err != nil {
			// A failed turn still reports the tokens it used.
			if usage != (Usage{Turns: turn}) {
				u := usage
				em.send(Event{Kind: EventUsage, Usage: &u})
			}
			return "", err
		}
		u := usage
		if !em.send(Event{Kind: EventUsage, Usage: &u}) {
			return "", errStopped
		}
		if strings.TrimSpace(msg.Content) != "" && !em.send(Event{Kind: EventText, Text: msg.Content}) {
			return "", errStopped
		}
		if len(msg.ToolCalls) == 0 {
			return msg.Content, nil
		}
		if turn >= maxTurns {
			return "", fmt.Errorf("%s: still calling tools after %d turns", a.name, maxTurns)
		}
		msgs = append(msgs, msg)
		for _, c := range msg.ToolCalls {
			call := &ToolCall{ID: c.ID, Name: c.Function.Name, Input: json.RawMessage(orEmptyObject(c.Function.Arguments))}
			if !em.send(Event{Kind: EventToolCall, Tool: call}) {
				return "", errStopped
			}
			out, isErr := "", true
			if tb == nil {
				out = fmt.Sprintf("no tool named %q", c.Function.Name)
			} else {
				out, isErr = tb.call(ctx, c.Function.Name, call.Input)
			}
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			res := &ToolCall{ID: c.ID, Name: c.Function.Name, Output: out, IsError: isErr}
			if !em.send(Event{Kind: EventToolResult, Tool: res}) {
				return "", errStopped
			}
			msgs = append(msgs, chatMessage{Role: "tool", ToolCallID: c.ID, Name: c.Function.Name, Content: out})
		}
	}
}

// turn streams one answer of the model. It sends each fragment as a delta and returns the
// whole message, with its tool calls put together from their fragments.
func (a *chatAgent) turn(ctx context.Context, req chatRequest, usage *Usage, em *emitter) (chatMessage, error) {
	resp, err := a.do(ctx, http.MethodPost, "/chat/completions", req)
	if err != nil {
		return chatMessage{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	msg := chatMessage{Role: "assistant"}
	var text strings.Builder
	var herr error
	dec := agenttap.NewDecoder(agenttap.FormatChat)
	dec.Each = func(data []byte) bool {
		var ch chatChunk
		if err := json.Unmarshal(data, &ch); err != nil {
			herr = fmt.Errorf("%s: reading the stream: %w", a.name, err)
			return false
		}
		if len(ch.Error) > 0 && string(ch.Error) != "null" {
			herr = fmt.Errorf("%s: %s", a.name, strings.TrimPrefix(apiMessage(data), ": "))
			return false
		}
		for _, c := range ch.Choices {
			if c.Delta.Content != "" {
				text.WriteString(c.Delta.Content)
				if !em.send(Event{Kind: EventDelta, Text: c.Delta.Content}) {
					herr = errStopped
					return false
				}
			}
			for _, tc := range c.Delta.ToolCalls {
				msg.ToolCalls = mergeToolCall(msg.ToolCalls, tc)
			}
		}
		return true
	}
	err = dec.Stream(resp.Body)
	// Count what the provider reported even when the stream then fails: the tokens were
	// spent, so a failed run must not be under-counted.
	usage.InputTokens += dec.InputTokens
	usage.OutputTokens += dec.OutputTokens
	usage.CachedTokens += dec.CacheReadTokens
	if herr != nil {
		return msg, herr
	}
	if err != nil {
		if ctx.Err() != nil {
			return msg, ctx.Err()
		}
		return msg, fmt.Errorf("%s: reading the stream: %w", a.name, err)
	}
	if dec.Dropped > 0 {
		return msg, fmt.Errorf("%s: reading the stream: an event was too large or not JSON", a.name)
	}
	msg.Content = text.String()
	for i := range msg.ToolCalls {
		c := &msg.ToolCalls[i]
		c.Index, c.Type = nil, "function"
		if c.ID == "" {
			c.ID = callID()
		}
	}
	return msg, nil
}

// mergeToolCall adds one streamed fragment of a tool call. Fragments with the same index
// are one call; an API that sends no index sends each call whole, or keeps its id.
func mergeToolCall(calls []chatToolCall, f chatToolCall) []chatToolCall {
	i := -1
	switch {
	case f.Index != nil:
		i = slices.IndexFunc(calls, func(c chatToolCall) bool { return c.Index != nil && *c.Index == *f.Index })
	case f.ID != "":
		i = slices.IndexFunc(calls, func(c chatToolCall) bool { return c.ID == f.ID })
	}
	if i < 0 {
		return append(calls, f)
	}
	c := &calls[i]
	if f.ID != "" {
		c.ID = f.ID
	}
	if f.Function.Name != "" {
		c.Function.Name = f.Function.Name
	}
	c.Function.Arguments += f.Function.Arguments
	return calls
}

func orEmptyObject(s string) string {
	if strings.TrimSpace(s) == "" {
		return "{}"
	}
	return s
}

// callID makes a tool call id for an API that sent none: nine letters and digits, the
// form Mistral takes.
func callID() string {
	const abc = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	b := make([]byte, 9)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = abc[int(b[i])%len(abc)]
	}
	return string(b)
}

package protocol

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// A view is one tool list the MCP surface serves: brief or full, and the tool groups it
// keeps. A tool's group is its name up to the first "_": source_get_file is in source,
// function_call in function. A client that needs only some groups lists only those,
// with /mcp?tools=source,function (and brief or full beside them), so its model reads a
// shorter list. The gateway keeps one MCP server per view, and every load of the
// backends updates each, so a session that stays open is told of the change.
type view struct {
	brief  bool
	core   bool   // keeps only coreTools, with the short coreInstructions and coreDescriptions
	schema bool   // a brief list that also has each tool's outputSchema and sends structuredContent (?tools=schema)
	groups string // the groups kept, sorted and comma-joined; "" keeps every tool
	plus   string // groups added to the view whatever core and groups keep (?tools=core+task), sorted and comma-joined
	repo   string // ?repo=: the repository a call that names none reads (scopeRepo)
	pin    bool   // ?pin=1: repo is the only repository a call may read (scopeRepo)
}

// coreTools are the tools an agent answering questions about code and history calls:
// /mcp?tools=core lists only them, so its model reads a list a fraction of the whole.
// Measured on the history benchmark, agents call these and almost never the rest.
// explain_symbol, explain_change, impact and relevant_tests are the built-ins an agent needs
// most before it changes code, listed as tools of their own (mcpbuiltin.go) so the model sees
// them and calls them without a function_call name; source_get_file_summary and
// source_get_commit are the cheap reads of a file and a commit. source_get_schema and
// function_list are left out: the notes name the tables and the built-ins, and no agent on
// the benchmark called them.
var coreTools = []string{
	"source_list_repositories", "source_run_query",
	"source_list_history", "source_list_authors", "source_get_blame",
	"source_get_file", "source_get_file_summary", "source_get_commit",
	"source_find_files", "source_search",
	"function_call", "explain_symbol", "explain_change", "impact", "relevant_tests", "hot_files",
}

// CoreToolNames are the tools a bare /mcp lists (besides describe_tools), for the docs test.
func CoreToolNames() []string { return slices.Clone(coreTools) }

// maxViews bounds the views the gateway keeps. Past it, a view is built for its
// request and dropped after: its session works, but hears no list_changed.
const maxViews = 64

// groupWord is the form of a group name in ?tools=.
var groupWord = regexp.MustCompile(`^[a-z][a-z0-9]*$`)

// toolEntry is one listed tool: its rpc, its full and brief forms, and its handler.
type toolEntry struct {
	rpc         *transcode.Rpc
	full, brief *mcp.Tool
	briefOut    *mcp.Tool       // brief with the outputSchema of full: the brief list of ?tools=schema
	call        mcp.ToolHandler // the handler of the brief view
	fullCall    mcp.ToolHandler // the handler of the full view: also sends structuredContent
}

// toolGroup is the group of a tool: its name up to the first "_"; a built-in listed as its
// own tool (explain_symbol) is in function, as function_call is.
func toolGroup(name string) string {
	if isDirectBuiltin(name) {
		return "function"
	}
	g, _, _ := strings.Cut(name, "_")
	return g
}

// has says whether the view lists the tool.
func (v view) has(name string) bool {
	if v.plus != "" && slices.Contains(strings.Split(v.plus, ","), toolGroup(name)) {
		return true
	}
	if v.core && !slices.Contains(coreTools, name) {
		return false
	}
	return v.groups == "" || slices.Contains(strings.Split(v.groups, ","), toolGroup(name))
}

// requestView is the view a request asks for with ?tools=: a comma list of brief, full,
// core, all, schema and group names, where the last of brief and full wins and no group
// keeps every tool. A ?tools= that names nothing is def, the default view
// (protocol.mcp.default_tools); one that names anything lists every tool of its groups
// unless it says core, and is brief unless it says full or protocol.mcp.brief is false.
// A group no tool has keeps nothing.
//
// ?repo= names one repository, by id or name, that a call naming none reads (scopeRepo).
// With ?pin=1 it is the only one: a call that names another is refused.
func requestView(r *http.Request, def view) (view, error) {
	if r == nil {
		return def, nil
	}
	repo := strings.TrimSpace(r.URL.Query().Get("repo"))
	if strings.Contains(repo, ",") || len(repo) > maxRepoArg {
		return def, fmt.Errorf("repo: %q is not one repository id or name", repo)
	}
	pin, err := pinParam(r.URL.Query().Get("pin"), repo)
	if err != nil {
		return def, err
	}
	v, err := toolsView(r, def)
	v.repo, v.pin = repo, pin
	return v, err
}

// pinParam reads ?pin=: "1" or "true" makes ?repo= the only repository a call may read;
// "", "0" and "false" leave it a default. A pin with no repo, or any other value, is refused.
func pinParam(raw, repo string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "0", "false":
		return false, nil
	case "1", "true":
		if repo == "" {
			return false, fmt.Errorf("pin: ?pin=1 needs ?repo= to name the repository")
		}
		return true, nil
	}
	return false, fmt.Errorf("pin: %q is not 1 or 0", raw)
}

// maxRepoArg bounds ?repo=, which is a view key: a repository id or an owner/name.
const maxRepoArg = 200

// toolsView is the view of a request's ?tools=, as requestView says.
func toolsView(r *http.Request, def view) (view, error) {
	return parseTools(toolsParam(r), def)
}

// toolsParam is the value of ?tools= with a plus kept as a plus: a query string reads an
// unescaped + as a space, but ?tools=core+task means core and task, so + is read as the
// character it is (%2B is the same). "" when the request has none.
func toolsParam(r *http.Request) string {
	for _, kv := range strings.Split(r.URL.RawQuery, "&") {
		k, v, _ := strings.Cut(kv, "=")
		if k, err := url.QueryUnescape(k); err != nil || k != "tools" {
			continue
		}
		v, err := url.QueryUnescape(strings.ReplaceAll(v, "+", "%2B"))
		if err != nil {
			return "\x00" // not readable: parseTools refuses it
		}
		return v
	}
	return ""
}

// ValidateTools says whether raw is a ?tools= value the gateway reads, for the tools that
// write one (ahto setup --tools). A value that names nothing is valid: it is the default view.
func ValidateTools(raw string) error {
	_, err := parseTools(raw, view{})
	return err
}

// parseTools reads a ?tools= value: comma-separated words, each a keyword or a group, or
// several joined with + (core+task): a plus adds what follows core to the core list, so one
// connection lists the core tools and the groups named. Where no core is among the joined
// words a plus is a comma, the groups of a list. A comma narrows, as it always has.
func parseTools(raw string, def view) (view, error) {
	words := strings.Split(raw, ",")
	if !slices.ContainsFunc(words, func(w string) bool { return strings.TrimSpace(w) != "" }) {
		return def, nil
	}
	v := view{brief: def.brief}
	var groups, plus []string
	for _, w := range words {
		w = strings.ToLower(strings.TrimSpace(w))
		if strings.Contains(w, "+") {
			parts := strings.Split(w, "+")
			for i, p := range parts {
				if parts[i] = strings.TrimSpace(p); !plusWord(parts[i]) {
					return v, fmt.Errorf("tools: %q is not core+group (a plus joins core and tool groups, such as core+task)", w)
				}
			}
			added := slices.DeleteFunc(parts, func(p string) bool { return p == "core" })
			if len(added) < len(parts) {
				v.core = true
				plus = append(plus, added...)
			} else {
				groups = append(groups, added...)
			}
			continue
		}
		switch {
		case w == "", w == DefaultToolsAll:
		case w == "brief":
			v.brief = true
		case w == "full":
			v.brief = false
		case w == "core":
			v.core = true
		case w == "schema":
			v.schema = true
		case groupWord.MatchString(w):
			groups = append(groups, w)
		default:
			return v, fmt.Errorf("tools: %q is not brief, full, core, all, schema or a tool group (the part of a tool name before the first _, such as source); join core and groups with a plus: core+task", w)
		}
	}
	v.schema = v.schema && v.brief // the full list has the outputSchemas already
	v.groups, v.plus = sortedJoin(groups), sortedJoin(plus)
	return v, nil
}

// plusWord says whether w can be joined with a plus: core, or a group name (not another keyword).
func plusWord(w string) bool {
	return w == "core" || (groupWord.MatchString(w) && !slices.Contains(toolsKeywords, w))
}

// toolsKeywords are the ?tools= words that are not groups.
var toolsKeywords = []string{"brief", "full", "core", "all", "schema"}

// sortedJoin is the words sorted, without repeats, comma-joined.
func sortedJoin(words []string) string {
	slices.Sort(words)
	return strings.Join(slices.Compact(words), ",")
}

// server is the MCP server of a view, made and filled on its first request.
func (g *Gateway) server(v view) *mcp.Server {
	g.viewsMu.Lock()
	defer g.viewsMu.Unlock()
	if s := g.views[v]; s != nil {
		return s
	}
	s := g.newMCP(v)
	g.fill(s, v, g.entries, nil)
	if g.views == nil {
		g.views = map[view]*mcp.Server{}
	}
	if len(g.views) < maxViews {
		g.views[v] = s
	}
	return s
}

// setEntries makes entries the listed tools of every view. The caller holds g.mu.
func (g *Gateway) setEntries(entries []toolEntry) {
	g.viewsMu.Lock()
	defer g.viewsMu.Unlock()
	old := g.entries
	g.entries = entries
	for v, s := range g.views {
		g.fill(s, v, entries, old)
	}
}

// fill puts the entries the view keeps on s, takes off those of old that are gone, and
// lists the resources whose tools its groups keep: the core view lists few tools but can
// call every one, so it keeps the schema and file resources. The caller holds g.viewsMu.
func (g *Gateway) fill(s *mcp.Server, v view, entries, old []toolEntry) {
	listed, grouped := map[string]*transcode.Rpc{}, map[string]*transcode.Rpc{}
	all := v
	all.core = false
	for _, e := range entries {
		if all.has(e.full.Name) {
			grouped[e.full.Name] = e.rpc
		}
		if !v.has(e.full.Name) {
			continue
		}
		tool, call := v.form(e)
		s.AddTool(tool, call)
		listed[tool.Name] = e.rpc
	}
	var gone []string
	for _, e := range old {
		if _, ok := listed[e.full.Name]; !ok && v.has(e.full.Name) {
			gone = append(gone, e.full.Name)
		}
	}
	s.RemoveTools(gone...)
	g.addResources(s, grouped, v)
}

// form is the tool of e as the view lists it, with its handler.
func (v view) form(e toolEntry) (*mcp.Tool, mcp.ToolHandler) {
	tool, call := e.full, e.fullCall
	if v.brief {
		tool, call = e.brief, e.call
		if v.schema {
			tool, call = e.briefOut, e.fullCall
		}
	}
	if v.core {
		tool = coreTool(tool)
	}
	return tool, call
}

// viewHandler serves an MCP transport, refusing a ?tools= it cannot read with the reason.
func (g *Gateway) viewHandler(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := requestView(r, g.settings.MCP.defaultView()); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// A session that is unknown, ended or idle out is a 401, not a tool error in a 200: the
		// client then asks its headers command again instead of keeping a dead session.
		if f := g.identity().SessionError; f != nil {
			if c := CallerOf(r.Context()); c != nil && c.HasSession {
				if err := f(c); err != nil {
					w.Header().Set("WWW-Authenticate", `Ahto-Session realm="ahto"`)
					writeProblem(w, FromError(err))
					return
				}
			}
		}
		h.ServeHTTP(w, r)
	})
}

// requestServer is the server of the view a request asks for; nil when ?tools= cannot
// be read, which viewHandler has refused.
func (g *Gateway) requestServer(r *http.Request) *mcp.Server {
	v, err := requestView(r, g.settings.MCP.defaultView())
	if err != nil {
		return nil
	}
	return g.server(v)
}

// scopeRepo fills the repository of a tool call that names none with the view's ?repo=.
// An agent working on one repository then reads only it: a call with no repository
// otherwise answers from every repository in the lake (source_search), or is refused
// when several hold the path or the name. A call that names a repository keeps it.
//
// With pin (?pin=1) the view is a read-only window on that one repository, for a caller
// that has no scoped grant to enforce it (identity off, atlas/rfc/0030). A call is refused
// when it names another repository (the name and the id of one repository are the same
// one, see samePin), when it names several (repositories), when its tool takes no
// repository (source_list_repositories, source_run_query: they read across the lake),
// when it changes anything (a write tool), or when it is function_call, whose wasm
// functions may query the whole lake; the direct built-ins (explain_symbol and the
// others) stay. Resources are held to the same pin (readFile).
func (g *Gateway) scopeRepo(repo string, pin bool) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if call, ok := req.(*mcp.CallToolRequest); ok && method == "tools/call" && call.Params != nil {
				key := g.repoArg(call.Params.Name)
				var a *argSet
				if key != "" || pin {
					a, ctx = argsFor(ctx, call.Params.Arguments)
				}
				if pin && call.Params.Name != DescribeTools {
					if why := g.pinRefusal(a, call.Params.Name, key, repo); why != "" {
						return toolError(invalid(errors.New(why))), nil
					}
				}
				if key != "" {
					if pin {
						a.set(key, mustJSON(repo)) // the pinned repository as the view wrote it, not as the call did
						call.Params.Arguments, _ = a.bytes()
					} else {
						call.Params.Arguments = withDefaultArg(a, key, repo)
					}
				}
			}
			return next(ctx, method, req)
		}
	}
}

// mustJSON is v as JSON; v is a string here, which always encodes.
func mustJSON(v string) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// pinRefusal is why a call to tool is not allowed on a view pinned to repo, "" when it is.
// key is the tool's repository argument ("" when it has none).
func (g *Gateway) pinRefusal(a *argSet, tool, key, repo string) string {
	e, known := g.entry(tool)
	switch {
	case !known:
		return fmt.Sprintf("%s is not a tool of a view pinned to %s", tool, repo)
	case key == "":
		return fmt.Sprintf("%s reads more than one repository: this connection is pinned to %s", tool, repo)
	case e.rpc.FullMethod() == functionCall && !isDirectBuiltin(tool):
		return fmt.Sprintf("%s can read every repository: this connection is pinned to %s", tool, repo)
	case !ReadOnly(e.rpc) && !isDirectBuiltin(tool):
		return fmt.Sprintf("%s changes things: this connection is pinned to %s and only reads", tool, repo)
	}
	m, isObject := a.object()
	if !isObject {
		return ""
	}
	if _, many := m["repositories"]; many {
		return fmt.Sprintf("repositories: this connection is pinned to %s, which is one repository", repo)
	}
	if raw, ok := m[key]; ok {
		var have string
		if err := json.Unmarshal(raw, &have); err != nil {
			return fmt.Sprintf("%s: this connection is pinned to %s, not %s", key, repo, raw)
		}
		if have = strings.TrimSpace(have); have != "" && !g.samePin(repo, have) {
			return fmt.Sprintf("%s: this connection is pinned to %s, not %s", key, repo, have)
		}
	}
	return ""
}

// samePin says whether name is the pinned repository: the same text, or a name and an id
// (or identity key) that Options.ResolveRepo resolves to one repository. A name that
// resolves to nothing, or to a different repository, is another one.
func (g *Gateway) samePin(pin, name string) bool {
	if strings.EqualFold(pin, name) {
		return true
	}
	if g.opts.ResolveRepo == nil {
		return false
	}
	a, _, ok := g.opts.ResolveRepo(pin)
	b, _, ok2 := g.opts.ResolveRepo(name)
	return ok && ok2 && a != "" && a == b
}

// repoArg is the argument that names a tool's repository, repo or repository; "" when
// the tool takes none or is unknown. alias is the other name, which aliasArgs accepts
// it (argAliases).
func (g *Gateway) repoArg(tool string) string {
	for _, k := range []string{"repo", "repository"} {
		if g.hasArg(tool, k) {
			return k
		}
	}
	return ""
}

// argAlias is another name agents write for an argument: a call of a tool that has key in
// its schema, and not alias, reads alias as key.
type argAlias struct {
	alias, key string
	tool       string // the only tool the alias is for; "" is every tool with key
	// same refuses both names with different values; otherwise key wins.
	same bool
}

var argAliases = []argAlias{
	{alias: "repository", key: "repo", same: true},
	{alias: "repo", key: "repository", same: true},
	{alias: "query", key: "text", tool: "source_search"},
	{alias: "pattern", key: "text", tool: "source_search"},
	{alias: "symbol", key: "name"},
}

// hasArg says whether the schema of tool has the argument name.
func (g *Gateway) hasArg(tool, name string) bool {
	e, ok := g.entry(tool)
	if !ok {
		return false
	}
	in, _ := e.full.InputSchema.(map[string]any)
	props, _ := in["properties"].(map[string]any)
	_, ok = props[name]
	return ok
}

// aliasArgs reads the other names of argAliases, so that a call does not fail on the
// name of an argument. It runs before scopeRepo and before the tool decodes its
// arguments, so the source_*, security_* and direct built-in tools share this one rule.
func (g *Gateway) aliasArgs(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		if call, ok := req.(*mcp.CallToolRequest); ok && method == "tools/call" && call.Params != nil {
			tool := call.Params.Name
			for _, al := range argAliases {
				if al.tool != "" && al.tool != tool || !mayHaveArg(call.Params.Arguments, al.alias) ||
					!g.hasArg(tool, al.key) || g.hasArg(tool, al.alias) {
					continue
				}
				var a *argSet
				a, ctx = argsFor(ctx, call.Params.Arguments)
				args, err := renameArg(a, al.alias, al.key, al.same)
				if err != nil {
					return toolError(invalid(err)), nil
				}
				call.Params.Arguments = args
			}
		}
		return next(ctx, method, req)
	}
}

// mayHaveArg is false when args cannot hold the argument name: it is not there spelled
// plainly, and there is no backslash (a JSON-escaped spelling of the key). One byte scan, so
// most calls, which do not write the alias, decode nothing.
func mayHaveArg(args json.RawMessage, name string) bool {
	return bytes.Contains(args, []byte(`"`+name+`"`)) || bytes.Contains(args, []byte(`\`))
}

// renameArg is the arguments with the argument from written as to; to wins when both are
// given, and with same two different values are an error. Arguments that are not a JSON
// object are kept, for the tool to refuse.
func renameArg(a *argSet, from, to string, same bool) (json.RawMessage, error) {
	m, isObject := a.object()
	v, ok := m[from]
	if !isObject || !ok {
		return a.bytes()
	}
	if w, both := m[to]; both {
		if same {
			var x, y any
			if json.Unmarshal(v, &x) != nil || json.Unmarshal(w, &y) != nil || !reflect.DeepEqual(x, y) {
				return nil, fmt.Errorf("%s and %s name the same repository and differ: give one, or the same value", to, from)
			}
		}
		v = w
	}
	delete(m, from)
	a.set(to, v)
	return a.bytes()
}

// withDefaultArg is the arguments with key set to value when they have no key, or an empty
// one. Arguments that are not a JSON object are kept as they are, for the tool to refuse.
func withDefaultArg(a *argSet, key, value string) json.RawMessage {
	m, isObject := a.object()
	if !isObject {
		return a.raw
	}
	var have string
	if raw, ok := m[key]; ok && (json.Unmarshal(raw, &have) != nil || strings.TrimSpace(have) != "") {
		return a.raw
	}
	v, _ := json.Marshal(value)
	a.set(key, v)
	out, _ := a.bytes() // on a failed encode a.raw is still the arguments as they came
	return out
}

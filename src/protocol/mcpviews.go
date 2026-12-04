package protocol

import (
	"fmt"
	"net/http"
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
func requestView(r *http.Request, def view) (view, error) {
	if r == nil {
		return def, nil
	}
	words := strings.Split(r.URL.Query().Get("tools"), ",")
	if !slices.ContainsFunc(words, func(w string) bool { return strings.TrimSpace(w) != "" }) {
		return def, nil
	}
	v := view{brief: def.brief}
	var groups []string
	for _, w := range words {
		switch w = strings.ToLower(strings.TrimSpace(w)); {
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
			return v, fmt.Errorf("tools: %q is not brief, full, core, all, schema or a tool group (the part of a tool name before the first _, such as source)", w)
		}
	}
	v.schema = v.schema && v.brief // the full list has the outputSchemas already
	slices.Sort(groups)
	v.groups = strings.Join(slices.Compact(groups), ",")
	return v, nil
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
	g.addResources(s, grouped)
}

// viewHandler serves an MCP transport, refusing a ?tools= it cannot read with the reason.
func (g *Gateway) viewHandler(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := requestView(r, g.settings.MCP.defaultView()); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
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

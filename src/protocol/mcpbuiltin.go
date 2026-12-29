package protocol

import (
	"context"
	"encoding/json"
	"fmt"
	optionsv1 "github.com/inorbithr/ahto/sdk/go/ahto/options/v1"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/proto"

	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// functionCall is the rpc the direct built-in tools forward to, and the one whose Call of a
// built-in needs no write token (ChangesNothing).
const functionCall = "/ahto.function.v1.FunctionService/Call"

// functionTest is FunctionService.Test: read-only (it keeps nothing) but it compiles and
// runs a module the caller sends (RunsCallerCode).
const functionTest = "/ahto.function.v1.FunctionService/Test"

// RunsCallerCode says whether rpc runs code the caller sends although it is read-only:
// FunctionService.Test, whose wasm runs in the function sandbox and keeps nothing. Its
// read-only mark stays (MCP hints, keyed writes, grants, the journal and public mode read
// it); only the write gate reads this. On a gateway with protocol.allow_remote and sign-in
// off such a call needs the write token like a write (allowWrite, atlas/adr/0071). The
// sweep of every other read-only rpc for the same class is in ADR 0071; none is.
func RunsCallerCode(rpc *transcode.Rpc) bool { return rpc.FullMethod() == functionTest }

// directBuiltin is a built-in of the function service that the MCP lists as a tool of its
// own: the four an agent needs before it changes code. The built-in itself is defined in
// src/source (agentTools); this is only how an agent reaches it without a function_call name.
type directBuiltin struct {
	name, description string
	args              []string // the arguments it takes, besides repository and commit
	required          []string
}

var directBuiltins = []directBuiltin{
	{"explain_symbol", `Symbols, up to 8 names: definition, callers, tests; section=code or history.`,
		[]string{"name", "path", "section", "limit"}, []string{"name"}},
	{"explain_change", `What a diff or a set of paths changes: symbols, callers, tests and owners.`,
		[]string{"name", "path", "paths", "diff", "limit"}, nil},
	{"impact", `What a diff or a set of paths reaches: callers, dependents and tests.`,
		[]string{"name", "path", "paths", "diff", "limit"}, nil},
	{"relevant_tests", `The tests to run for a diff or a set of paths.`,
		[]string{"name", "path", "paths", "diff", "limit"}, nil},
	{"hot_files", `The most changed files: over the last N non-merge commits, or since and until.`,
		[]string{"last", "since", "until", "path", "limit"}, nil},
}

// directArgDocs says each argument in a few words.
var directArgDocs = map[string]string{
	"repository": `The repository: its id from source_list_repositories, or its name.`,
	"commit":     `The commit to read at; the head if empty.`,
	"name":       `The symbol name.`,
	"path":       `A file path, to narrow the symbol or the change.`,
	"paths":      `File paths, comma separated.`,
	"diff":       `A unified diff.`,
	"section":    `One section of the answer.`,
	"limit":      `At most this many rows.`,
	"last":       `Only the newest N non-merge commits.`,
	"since":      `From this time on, or after this commit, tag or branch.`,
	"until":      `Only commits before this time.`,
}

func isDirectBuiltin(name string) bool {
	return slices.ContainsFunc(directBuiltins, func(d directBuiltin) bool { return d.name == name })
}

// directEntries lists the direct built-ins as tools: each forwards to function_call with its
// name, read-only because a built-in only reads the lake. None when function_call is not one
// of entries (Allow and Deny left it out), and one of them is left out when Allow or Deny
// name it.
func (g *Gateway) directEntries(entries []toolEntry) []toolEntry {
	var fc *toolEntry
	for i := range entries {
		if entries[i].rpc.FullMethod() == functionCall {
			fc = &entries[i]
		}
	}
	if fc == nil {
		return nil
	}
	var out []toolEntry
	for _, d := range directBuiltins {
		if !(Policy{Allow: g.settings.MCP.Allow, Deny: g.settings.MCP.Deny}).Allows(d.name, d.name, d.name) {
			continue
		}
		f := *fc.full
		f.Name, f.Title, f.Description = d.name, toolTitle(d.name), d.description
		f.InputSchema = withSizeArgs(d.schema(), false)
		f.Annotations = &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, DestructiveHint: new(false), OpenWorldHint: new(false)}
		tool := &f
		out = append(out, toolEntry{
			rpc: fc.rpc, full: tool, brief: briefTool(tool), briefOut: briefToolOut(tool),
			call: d.forward(g.call(fc.rpc, false)), fullCall: d.forward(g.call(fc.rpc, true)),
		})
	}
	return out
}

func (d directBuiltin) schema() map[string]any {
	prop := func(n string) map[string]any {
		typ := "string"
		if n == "limit" || n == "last" {
			typ = "integer"
		}
		return map[string]any{"type": typ, "description": directArgDocs[n]}
	}
	props := map[string]any{"repository": prop("repository"), "commit": prop("commit")}
	for _, a := range d.args {
		props[a] = prop(a)
	}
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(d.required) > 0 {
		req := make([]any, len(d.required))
		for i, r := range d.required {
			req[i] = r
		}
		s["required"] = req
	}
	return s
}

// forward turns the arguments of the tool into those of function_call: the built-in's name,
// repository and commit_oid, and the rest as its string args.
func (d directBuiltin) forward(call mcp.ToolHandler) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var in *argSet
		in, ctx = argsFor(ctx, req.Params.Arguments)
		out, err := d.callArgs(in)
		if err != nil {
			return toolError(invalid(err)), nil
		}
		// The call decodes max_bytes and skip from these arguments: hand it the map built here.
		ctx = context.WithValue(ctx, argSetKey{}, out)
		r := *req
		p := *req.Params
		p.Arguments = out.raw
		r.Params = &p
		return call(ctx, &r)
	}
}

// callArgs is the arguments of function_call for the built-in, built from the decoded
// arguments of the tool.
func (d directBuiltin) callArgs(a *argSet) (*argSet, error) {
	in, ok := a.object()
	if !ok {
		return nil, fmt.Errorf("the arguments must be a JSON object: %w", a.err)
	}
	name, _ := json.Marshal(d.name)
	out := map[string]json.RawMessage{"name": name}
	fnArgs := map[string]string{}
	keys := make([]string, 0, len(in))
	for k := range in {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := in[k]
		switch {
		case k == ArgMaxBytes || k == ArgSkip:
			out[k] = v
		case k == "repository" || k == "commit":
			var s string
			if err := json.Unmarshal(v, &s); err != nil {
				return nil, fmt.Errorf("%s must be a string", k)
			}
			if k == "commit" {
				k = "commit_oid"
			}
			out[k], _ = json.Marshal(s)
		case slices.Contains(d.args, k):
			s, err := argText(v)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", k, err)
			}
			if s != "" {
				fnArgs[k] = s
			}
		default:
			return nil, fmt.Errorf("%s takes no argument %q", d.name, k)
		}
	}
	for _, r := range d.required {
		if fnArgs[r] == "" {
			return nil, fmt.Errorf("%s needs %s", d.name, r)
		}
	}
	out["args"], _ = json.Marshal(fnArgs)
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	return &argSet{raw: raw, m: out, decoded: true}, nil
}

// argText reads an argument as the text function_call takes: a string, a number, or a list of
// strings joined with commas.
func argText(v json.RawMessage) (string, error) {
	var s string
	if json.Unmarshal(v, &s) == nil {
		return s, nil
	}
	var n json.Number
	if json.Unmarshal(v, &n) == nil {
		return n.String(), nil
	}
	var l []string
	if json.Unmarshal(v, &l) == nil {
		return strings.Join(l, ","), nil
	}
	return "", fmt.Errorf("must be a string, a number or a list of strings (got %s)", strconv.Quote(string(v)))
}

// ChangesNothing is the one per-call answer to "does this call change nothing": the rpc is
// read-only (ReadOnly), or it is FunctionService.Call of a function the builtin hook names.
// It reads the request's name field. A nil hook answers as ReadOnly alone, so a wasm function
// stays a write. Invoke and the identity checks (public visitor, member) all use it.
func ChangesNothing(rpc *transcode.Rpc, req proto.Message, builtin func(string) bool) bool {
	if ReadOnly(rpc) {
		return true
	}
	if builtin == nil || rpc.FullMethod() != functionCall {
		return false
	}
	m := req.ProtoReflect()
	f := m.Descriptor().Fields().ByName("name")
	return f != nil && builtin(m.Get(f).String())
}

// LowersToRead says whether rpc is the one whose declared need the request lowers: a call of
// a function (NEED_RUNS_DISPATCH) that only reads the lake, a built-in, needs only read.
func LowersToRead(rpc *transcode.Rpc) bool { return rpc.FullMethod() == functionCall }

// NeedFor is the need a call of rpc with req must meet: the rpc's declared need (Needs),
// lowered to NEED_READ for a function call the builtin hook names. The failure direction is
// closed: a request that is not clearly a built-in keeps the stronger need.
func NeedFor(rpc *transcode.Rpc, req proto.Message, builtin func(string) bool) optionsv1.Need {
	n := Needs(rpc)
	if n == optionsv1.Need_NEED_RUNS_DISPATCH && LowersToRead(rpc) && ChangesNothing(rpc, req, builtin) {
		return optionsv1.Need_NEED_READ
	}
	return n
}

package protocol

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// The MCP resources: the lake's schema and the files of a commit, for a client that
// attaches context by URI rather than by a tool call. Each is read through its tool
// (source_get_schema, source_get_file) with g.Call, so the policy and the surface
// rules are the tool's, and a resource is listed only while its tool is.
const (
	// SchemaURI is the schema of every lake table, as source_get_schema answers it.
	SchemaURI = "ahto://schema"
	// FileTemplate is one file of a commit: the repository's id, a commit (an id, a
	// branch, a tag, or HEAD or "-" for the default branch head) and the path.
	FileTemplate = "ahto://{repo}/{commit}/{+path}"

	schemaTool = "source_get_schema"
	fileTool   = "source_get_file"
)

// addResources puts the resources whose tools rpcs has on s and takes the others off, so
// a view without the source tools has no source resources. The caller holds g.viewsMu.
func (g *Gateway) addResources(s *mcp.Server, rpcs map[string]*transcode.Rpc, v view) {
	// A pinned view has no schema: source_get_schema is refused there (scopeRepo), as it
	// names every table of the lake.
	if rpc := rpcs[schemaTool]; rpc != nil && !v.pin {
		s.AddResource(&mcp.Resource{
			URI: SchemaURI, Name: "schema", Title: "Lake schema", MIMEType: "application/json",
			Description: "Every table of the lake with its columns, types and descriptions, for writing source_run_query SQL.",
		}, g.readSchema(rpc))
	} else {
		s.RemoveResources(SchemaURI)
	}
	if rpc := rpcs[fileTool]; rpc != nil {
		s.AddResourceTemplate(&mcp.ResourceTemplate{
			URITemplate: FileTemplate, Name: "file", Title: "File at a commit", MIMEType: "text/plain",
			Description: "The text of a file at a commit: repo is the repository id, commit an id, branch or tag, or HEAD or - for the head. " +
				"A long file answers its first part; _meta says truncated and next_start_line, and source_get_file with start_line reads on.",
		}, g.readFile(rpc, v))
	} else {
		s.RemoveResourceTemplates(FileTemplate)
	}
}

// readSchema answers SchemaURI.
func (g *Gateway) readSchema(rpc *transcode.Rpc) mcp.ResourceHandler {
	return func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		raw, err := g.callResource(ctx, rpc, req.Params.URI, map[string]any{})
		if err != nil {
			return nil, err
		}
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI, MIMEType: "application/json", Text: string(raw)}}}, nil
	}
}

// readFile answers a URI of FileTemplate with the file's text. A binary file has no
// text; its _meta says binary and raw_url.
//
// On a pinned view only the pinned repository's files are served; another answers not found,
// as a repository the lake does not have does, so the URI does not say it exists.
func (g *Gateway) readFile(rpc *transcode.Rpc, v view) mcp.ResourceHandler {
	return func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		uri := req.Params.URI
		repo, commit, path, err := fileURI(uri)
		if err != nil {
			return nil, mcp.ResourceNotFoundError(uri)
		}
		if v.pin {
			if !g.samePin(v.repo, repo) {
				return nil, mcp.ResourceNotFoundError(uri)
			}
			repo = v.repo
		}
		raw, err := g.callResource(ctx, rpc, uri, map[string]any{"repo": repo, "commit": commit, "path": path, "content": true})
		if err != nil {
			return nil, err
		}
		var f struct {
			Text          string `json:"text"`
			Binary        bool   `json:"binary"`
			RawURL        string `json:"raw_url"`
			TotalLines    int    `json:"total_lines"`
			Truncated     bool   `json:"truncated"`
			NextStartLine int    `json:"next_start_line"`
		}
		if err := json.Unmarshal(raw, &f); err != nil {
			return nil, err
		}
		c := &mcp.ResourceContents{URI: uri, MIMEType: "text/plain", Text: f.Text, Meta: mcp.Meta{"total_lines": f.TotalLines}}
		if f.Binary {
			c.MIMEType = "application/octet-stream"
			c.Meta["binary"], c.Meta["raw_url"] = true, f.RawURL
		}
		if f.Truncated {
			c.Meta["truncated"], c.Meta["next_start_line"] = true, f.NextStartLine
		}
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{c}}, nil
	}
}

// callResource calls rpc with args as the MCP surface does. A NotFound is the resource
// error of MCP; any other failure says the problem as the tools do.
func (g *Gateway) callResource(ctx context.Context, rpc *transcode.Rpc, uri string, args map[string]any) ([]byte, error) {
	in, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	msg, err := Decode(rpc, in)
	if err != nil {
		return nil, err
	}
	raw, err := g.Call(ctx, SurfaceMCP, rpc, msg)
	if status.Code(err) == codes.NotFound {
		return nil, mcp.ResourceNotFoundError(uri)
	}
	if err != nil {
		return nil, errors.New(string(FromError(err).JSON()))
	}
	return raw, nil
}

// fileURI splits ahto://{repo}/{commit}/{+path}; HEAD and "-" are the head (an empty
// commit). Each part is unescaped.
func fileURI(uri string) (repo, commit, path string, err error) {
	rest, ok := strings.CutPrefix(uri, "ahto://")
	parts := strings.SplitN(rest, "/", 3)
	if !ok || len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return "", "", "", errors.New("not a file URI")
	}
	for i, p := range parts {
		if parts[i], err = url.PathUnescape(p); err != nil {
			return "", "", "", err
		}
	}
	if commit = parts[1]; commit == "HEAD" || commit == "-" {
		commit = ""
	}
	return parts[0], commit, parts[2], nil
}

package protocol

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/inorbithr/ahto/skills"
)

// skillCall is a client's params for both skills methods.
type skillCall struct {
	mcp.ParamsBase
	Cursor string `json:"cursor,omitempty"`
	URI    string `json:"uri,omitempty"`
}

// rawResult keeps a custom method's result as it came over the wire.
type rawResult struct {
	mcp.ResultBase
	raw map[string]any
}

func (r *rawResult) UnmarshalJSON(b []byte) error { return json.Unmarshal(b, &r.raw) }

// The server declares the skills extension, lists and gets its shipped skill in the
// SEP-2640 shape (cache hints only for a protocol that has them), refuses an unknown
// skill or cursor with invalid params, and serves the skill's files as resources.
func TestMCPSkills(t *testing.T) {
	_, url := serve(t, Settings{})
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	for _, m := range []string{methodListSkills, methodGetSkill} {
		if err := mcp.AddSendingCustomMethod[*skillCall, *rawResult](client, m); err != nil {
			t.Fatal(err)
		}
	}
	c, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: url + "/mcp?tools=all", DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	call := func(method string, p *skillCall) (map[string]any, error) {
		r, err := mcp.CallCustomMethod[*skillCall, *rawResult](t.Context(), c, method, p)
		if err != nil {
			return nil, err
		}
		return r.raw, nil
	}

	init := c.InitializeResult()
	if ext, _ := init.Capabilities.Extensions[SkillsExtension].(map[string]any); ext == nil || ext["directoryRead"] != false {
		t.Fatalf("capabilities: %+v", init.Capabilities.Extensions)
	}
	if !strings.Contains(init.Instructions, "skill://ahto-mcp/SKILL.md") {
		t.Error("the instructions do not name the skill")
	}

	all, err := skills.All()
	if err != nil {
		t.Fatal(err)
	}
	md := all[0].Files[0].Data
	const uri = "skill://ahto-mcp/SKILL.md"

	// The client negotiated 2026-07-28 and says so in _meta: resultType and the cache hints.
	list, err := call(methodListSkills, &skillCall{})
	if err != nil {
		t.Fatal(err)
	}
	if init.ProtocolVersion < skillCacheVersion || list["resultType"] != "complete" || list["ttlMs"] != float64(skillTTLMs) || list["cacheScope"] != "public" {
		t.Errorf("skills/list on %s: %v", init.ProtocolVersion, list)
	}
	// An older protocol gets the bare result.
	if e := envelope(mcp.Meta{mcp.MetaKeyProtocolVersion: "2025-11-25"}); e != (skillEnvelope{}) || envelope(nil) != (skillEnvelope{}) {
		t.Errorf("envelope for an old protocol: %+v", e)
	}
	sk := list["skills"].([]any)[0].(map[string]any)
	front := sk["frontmatter"].(map[string]any)
	res := sk["resources"].([]any)[0].(map[string]any)
	if sk["uri"] != uri || front["name"] != "ahto-mcp" || front["description"] != all[0].Description ||
		res["uri"] != uri || !strings.HasPrefix(res["digest"].(string), "sha256:") || res["size"] != float64(len(md)) {
		t.Errorf("skills/list entry: %v", sk)
	}

	got, err := call(methodGetSkill, &skillCall{URI: uri})
	if err != nil {
		t.Fatal(err)
	}
	if got["resultType"] != "complete" || got["skill"].(map[string]any)["uri"] != uri {
		t.Errorf("skills/get: %v", got)
	}

	for _, bad := range []struct {
		method string
		p      *skillCall
	}{
		{methodGetSkill, &skillCall{URI: "skill://nope/SKILL.md"}},
		{methodListSkills, &skillCall{Cursor: "x"}},
	} {
		_, err := call(bad.method, bad.p)
		var rpcErr *jsonrpc.Error
		if !errors.As(err, &rpcErr) || rpcErr.Code != jsonrpc.CodeInvalidParams {
			t.Errorf("%s %+v: %v, want invalid params", bad.method, bad.p, err)
		}
	}

	// The skill's files are resources, byte for byte the embedded ones.
	read, err := c.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: uri})
	if err != nil || len(read.Contents) != 1 || read.Contents[0].Text != string(md) || read.Contents[0].MIMEType != "text/markdown" {
		t.Fatalf("resources/read %s: %v", uri, err)
	}
}

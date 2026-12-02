package protocol

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/inorbithr/ahto/skills"
)

// The MCP skills extension (SEP-2640): a client lists the skills a server ships with
// skills/list, fetches one with skills/get and reads its files as resources. go-sdk
// v1.9.0 has no extensions/skills package yet, so this is the server side of it on the
// SDK's custom methods, with the same wire shapes.
const (
	SkillsExtension  = "io.modelcontextprotocol/skills"
	methodListSkills = "skills/list"
	methodGetSkill   = "skills/get"
	// skillCacheVersion is the first protocol version whose results carry
	// resultType, ttlMs and cacheScope.
	skillCacheVersion = "2026-07-28"
	// skillTTLMs is how long a client may keep a skill: it changes only with ahto.
	skillTTLMs = 60 * 60 * 1000
)

// skillCapabilities is the server's capabilities with the skills extension declared.
// Tools, prompts and resources are added by the SDK as the server gets them.
func skillCapabilities() *mcp.ServerCapabilities {
	return &mcp.ServerCapabilities{Extensions: map[string]any{SkillsExtension: map[string]any{"directoryRead": false}}}
}

type skillResource struct {
	URI    string `json:"uri"`
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
}

type skillEntry struct {
	URI         string            `json:"uri"`
	Frontmatter map[string]string `json:"frontmatter"`
	Resources   []skillResource   `json:"resources"`
}

type listSkillsParams struct {
	mcp.ParamsBase
	Cursor string `json:"cursor,omitempty"`
}

type getSkillParams struct {
	mcp.ParamsBase
	URI string `json:"uri"`
}

// skillEnvelope is what both results carry when the protocol is new enough.
type skillEnvelope struct {
	ResultType string `json:"resultType,omitempty"`
	TTLMs      *int   `json:"ttlMs,omitempty"`
	CacheScope string `json:"cacheScope,omitempty"`
}

type listSkillsResult struct {
	mcp.ResultBase
	skillEnvelope
	Skills     []*skillEntry `json:"skills"`
	NextCursor string        `json:"nextCursor,omitempty"`
}

type getSkillResult struct {
	mcp.ResultBase
	skillEnvelope
	Skill *skillEntry `json:"skill"`
}

// envelope fills resultType and the cache hints for a request whose _meta names a
// protocol version that has them; an older one gets the bare result.
func envelope(meta mcp.Meta) skillEnvelope {
	if v, _ := meta[mcp.MetaKeyProtocolVersion].(string); v < skillCacheVersion {
		return skillEnvelope{}
	}
	ttl := skillTTLMs
	return skillEnvelope{ResultType: "complete", TTLMs: &ttl, CacheScope: "public"}
}

// shippedSkill is one embedded skill as an MCP entry, with its description and files.
type shippedSkill struct {
	entry       *skillEntry
	description string
	files       []skills.File
}

// shippedSkills are the embedded skills, read once. skills' own tests check they load.
var shippedSkills = sync.OnceValues(func() ([]shippedSkill, error) {
	all, err := skills.All()
	if err != nil {
		return nil, err
	}
	var out []shippedSkill
	for _, s := range all {
		front, err := skills.Frontmatter(s.Files[0].Data)
		if err != nil {
			return nil, err
		}
		e := &skillEntry{URI: skillURI(s.Name, "SKILL.md"), Frontmatter: front}
		for _, f := range s.Files {
			sum := sha256.Sum256(f.Data)
			e.Resources = append(e.Resources, skillResource{URI: skillURI(s.Name, f.Path), Digest: "sha256:" + hex.EncodeToString(sum[:]), Size: int64(len(f.Data))})
		}
		out = append(out, shippedSkill{entry: e, description: s.Description, files: s.Files})
	}
	return out, nil
})

func skillURI(name, file string) string { return "skill://" + name + "/" + file }

// addSkills registers skills/list and skills/get and serves every skill file as a
// resource. The capability itself is in the server's options (skillCapabilities).
func addSkills(s *mcp.Server) {
	mustRegister(mcp.AddReceivingCustomMethod(s, methodListSkills, func(_ context.Context, _ *mcp.ServerSession, p *listSkillsParams) (*listSkillsResult, error) {
		shipped, err := shippedSkills()
		if err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: err.Error()}
		}
		if p.Cursor != "" {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "skills/list: unknown cursor"}
		}
		out := &listSkillsResult{skillEnvelope: envelope(p.Meta), Skills: []*skillEntry{}}
		for _, sk := range shipped {
			out.Skills = append(out.Skills, sk.entry)
		}
		return out, nil
	}))
	mustRegister(mcp.AddReceivingCustomMethod(s, methodGetSkill, func(_ context.Context, _ *mcp.ServerSession, p *getSkillParams) (*getSkillResult, error) {
		shipped, err := shippedSkills()
		if err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: err.Error()}
		}
		for _, sk := range shipped {
			if sk.entry.URI == p.URI {
				return &getSkillResult{skillEnvelope: envelope(p.Meta), Skill: sk.entry}, nil
			}
		}
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: fmt.Sprintf("skills/get: no skill %q; skills/list names them", p.URI)}
	}))
	shipped, _ := shippedSkills() // an error is answered by skills/list
	for _, sk := range shipped {
		name := strings.TrimSuffix(strings.TrimPrefix(sk.entry.URI, "skill://"), "/SKILL.md")
		for _, f := range sk.files {
			uri, text, mime := skillURI(name, f.Path), string(f.Data), skillMIME(f.Path)
			res := &mcp.Resource{URI: uri, Name: name + "/" + f.Path, MIMEType: mime, Size: int64(len(f.Data))}
			if f.Path == "SKILL.md" {
				res.Title, res.Description = "Skill: "+name, sk.description
			}
			s.AddResource(res, func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
				return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: mime, Text: text}}}, nil
			})
		}
	}
}

// mustRegister stops on an error that only a programming mistake makes (a custom method
// named like a standard one).
func mustRegister(err error) {
	if err != nil {
		panic(err)
	}
}

func skillMIME(p string) string {
	switch strings.ToLower(path.Ext(p)) {
	case ".md":
		return "text/markdown"
	case ".json":
		return "application/json"
	default:
		return "text/plain"
	}
}

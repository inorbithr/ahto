package depwatch

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/deps"
	"github.com/inorbithr/ahto/src/internal/httpcache"
)

// NPM reads npm packages from the registry: one document per package, kept in Dir and
// asked again with its ETag, so a package that did not change costs a 304.
type NPM struct {
	Client *http.Client
	// Registry is the registry's base URL; https://registry.npmjs.org when empty.
	Registry string
	// Dir keeps the documents.
	Dir string
	// Now stamps the copies; time.Now when nil.
	Now func() time.Time
}

func (n *NPM) Ecosystem() string { return deps.NPM }

func (n *NPM) Source() string { return host(n.registry()) }

func (n *NPM) registry() string {
	return strings.TrimSuffix(cmp.Or(n.Registry, "https://registry.npmjs.org"), "/")
}

// Releases lists a package's versions with the dates of its document's time map; a
// deprecated version counts as yanked. When the registry fails, the kept copy answers.
func (n *NPM) Releases(ctx context.Context, q Query) ([]Release, error) {
	now := time.Now
	if n.Now != nil {
		now = n.Now
	}
	if err := os.MkdirAll(n.Dir, 0o750); err != nil {
		return nil, err
	}
	// A scoped name keeps its @ and escapes its slash, as the registry asks.
	c, err := httpcache.Fetch(ctx, n.Client, n.Dir, httpcache.Source{
		Name: q.Name, URL: n.registry() + "/" + url.PathEscape(q.Name), Agent: Agent,
	}, now())
	if err != nil {
		return nil, err
	}
	if c.Path == "" {
		return nil, c.Err
	}
	data, err := os.ReadFile(c.Path)
	if err != nil {
		return nil, err
	}
	return parseNPM(data)
}

func parseNPM(data []byte) ([]Release, error) {
	var doc struct {
		Time     map[string]string `json:"time"`
		Versions map[string]struct {
			Deprecated any `json:"deprecated"`
		} `json:"versions"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	out := make([]Release, 0, len(doc.Versions))
	for v, meta := range doc.Versions {
		r := Release{Version: v}
		if s, ok := meta.Deprecated.(string); ok && s != "" {
			r.Yanked = true
		}
		if t, err := time.Parse(time.RFC3339Nano, doc.Time[v]); err == nil {
			r.Published = t.UTC()
		}
		out = append(out, r)
	}
	return out, nil
}

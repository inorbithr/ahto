package depwatch

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"

	"github.com/inorbithr/ahto/src/deps"
)

// GoProxy reads Go modules from a module proxy (the GOPROXY protocol): the versions from
// @v/list, each one's date from its .info, and the retractions from the newest go.mod.
// Changed reads the module index, so a sync after the first asks only for what moved.
type GoProxy struct {
	Client *http.Client
	// Proxy is the proxy's base URL; https://proxy.golang.org when empty.
	Proxy string
	// Index is the module index's URL; https://index.golang.org/index when empty.
	Index string
	// Dates caps the .info requests per module and sync, newest versions first; 20 when 0.
	Dates int
	// Pages caps the index pages one Changed reads; 50 when 0.
	Pages int
}

func (g *GoProxy) Ecosystem() string { return deps.Go }

func (g *GoProxy) Source() string { return host(g.proxy()) }

func (g *GoProxy) proxy() string {
	return strings.TrimSuffix(cmp.Or(g.Proxy, "https://proxy.golang.org"), "/")
}

// Releases lists a module's versions. A path the proxy cannot serve (the standard
// library, a malformed path) is an error.
func (g *GoProxy) Releases(ctx context.Context, q Query) ([]Release, error) {
	if err := module.CheckPath(q.Name); err != nil {
		return nil, err
	}
	esc, err := module.EscapePath(q.Name)
	if err != nil {
		return nil, err
	}
	base := g.proxy() + "/" + esc + "/@v/"
	body, err := get(ctx, g.Client, base+"list")
	if err != nil {
		return nil, err
	}
	var vs []string
	for _, v := range strings.Fields(string(body)) {
		if semver.IsValid(v) {
			vs = append(vs, v)
		}
	}
	if len(vs) == 0 { // a module with no tagged version: @latest names its pseudo-version
		var info goInfo
		if err := getJSON(ctx, g.Client, g.proxy()+"/"+esc+"/@latest", &info); err != nil {
			return nil, err
		}
		vs = []string{info.Version}
	}
	semver.Sort(vs)
	out := make([]Release, len(vs))
	asked, limit := 0, cmp.Or(g.Dates, 20)
	for i := len(vs) - 1; i >= 0; i-- {
		out[i].Version = vs[i]
		if q.Dated[vs[i]] || asked >= limit {
			continue
		}
		asked++
		ev, err := module.EscapeVersion(vs[i])
		if err != nil {
			continue
		}
		var info goInfo
		if err := getJSON(ctx, g.Client, base+ev+".info", &info); err != nil {
			continue // undated this time; the next sync asks again
		}
		out[i].Published = info.Time
	}
	// The newest version's go.mod names the retracted ones.
	if ev, err := module.EscapeVersion(vs[len(vs)-1]); err == nil {
		if data, err := get(ctx, g.Client, base+ev+".mod"); err == nil {
			if f, err := modfile.ParseLax("go.mod", data, nil); err == nil {
				for _, r := range f.Retract {
					for i := range out {
						if semver.Compare(out[i].Version, r.Low) >= 0 && semver.Compare(out[i].Version, r.High) <= 0 {
							out[i].Yanked = true
						}
					}
				}
			}
		}
	}
	return out, nil
}

type goInfo struct {
	Version string
	Time    time.Time
}

// Changed reads the module index from since: the modules that published a version, the
// timestamp of the last entry read (since when none) and whether it read to the end.
func (g *GoProxy) Changed(ctx context.Context, since time.Time) (map[string]bool, time.Time, bool, error) {
	index := cmp.Or(g.Index, "https://index.golang.org/index")
	changed := map[string]bool{}
	last := since
	for range cmp.Or(g.Pages, 50) {
		u := index + "?since=" + url.QueryEscape(last.UTC().Format(time.RFC3339Nano)) + "&limit=2000"
		body, err := get(ctx, g.Client, u)
		if err != nil {
			return nil, since, false, err
		}
		n := 0
		sc := bufio.NewScanner(strings.NewReader(string(body)))
		sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
		for sc.Scan() {
			var e struct {
				Path      string
				Timestamp time.Time
			}
			if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
				return nil, since, false, fmt.Errorf("module index: %w", err)
			}
			n++
			changed[e.Path] = true
			if e.Timestamp.After(last) {
				last = e.Timestamp
			}
		}
		if n < 2000 {
			return changed, last, true, nil
		}
	}
	return changed, last, false, nil
}

// get reads url's body; a status other than 200 is an error.
func get(ctx context.Context, c *http.Client, u string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", Agent)
	if c == nil {
		c = http.DefaultClient
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", redact(u), resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 64<<20))
}

func getJSON(ctx context.Context, c *http.Client, u string, v any) error {
	body, err := get(ctx, c, u)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, v)
}

// Agent is the User-Agent of every request a sync sends.
const Agent = "ahto-deps-sync"

// redact is u without its query.
func redact(u string) string {
	if i := strings.IndexByte(u, '?'); i >= 0 {
		return u[:i]
	}
	return u
}

// host is the host of a URL, for package_versions.source.
func host(u string) string {
	if p, err := url.Parse(u); err == nil && p.Host != "" {
		return p.Host
	}
	return u
}

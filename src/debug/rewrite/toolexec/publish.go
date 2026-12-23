package toolexec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/debug/rewrite"
)

// listed is the part of `go list -json` the site table needs.
type listed struct {
	ImportPath string
	Dir        string
	GoFiles    []string
	Export     string
	Standard   bool
	ImportMap  map[string]string
	Module     *struct {
		Path      string
		Main      bool
		GoVersion string
	}
}

// BuildSites lists the probe sites a build of patterns (in dir) gets: it runs the rewriter
// over the same packages the wrapper selects, with the same configuration, and answers the
// sites. The table is made apart from the build, so a build served from the cache still has
// one. trimpath says the build uses -trimpath, which names files module path plus
// the file's path in the module, as runtime.Caller will.
func BuildSites(ctx context.Context, c Config, dir string, patterns []string, trimpath bool) ([]rewrite.Site, error) {
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}
	out, err := goList(ctx, dir, append([]string{"-json", "-export", "-deps"}, patterns...)...)
	if err != nil {
		return nil, err
	}
	cfg := &importcfg{files: map[string]string{}, mapping: map[string]string{}}
	var pkgs []listed
	for d := json.NewDecoder(bytes.NewReader(out)); ; {
		var p listed
		if err := d.Decode(&p); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, err
		}
		if p.Export != "" {
			cfg.files[p.ImportPath] = p.Export
		}
		pkgs = append(pkgs, p)
	}
	if err := cfg.addSDK(dir); err != nil {
		return nil, err
	}
	var sites []rewrite.Site
	for _, p := range pkgs {
		if p.Standard || p.Module == nil || !p.Module.Main || len(p.GoFiles) == 0 || strings.HasPrefix(p.ImportPath, rewrite.SDKPath) {
			continue
		}
		abs := make([]string, len(p.GoFiles))
		for i, f := range p.GoFiles {
			abs[i] = filepath.Join(p.Dir, f)
		}
		if ok, _ := Selected(c, abs); !ok {
			continue
		}
		root, mod := moduleOf(c, p.Dir)
		var in []rewrite.Source
		for _, f := range abs {
			src, err := os.ReadFile(f)
			if err != nil {
				return nil, err
			}
			name := f
			if rel, err := filepath.Rel(root, f); trimpath && err == nil {
				name = mod + "/" + filepath.ToSlash(rel)
			}
			in = append(in, rewrite.Source{Name: name, Src: src})
		}
		res, err := rewrite.Package(in, rewrite.Options{Path: p.ImportPath, GoVersion: "go" + strings.TrimPrefix(p.Module.GoVersion, "go"), Importer: cfg.importer()})
		if err != nil {
			continue // the wrapper falls back to the plain compile too
		}
		for _, r := range res {
			if r.Err == nil {
				sites = append(sites, r.Sites...)
			}
		}
	}
	sort.SliceStable(sites, func(i, j int) bool {
		if sites[i].File != sites[j].File {
			return sites[i].File < sites[j].File
		}
		return sites[i].Line < sites[j].Line
	})
	return sites, nil
}

// batchSites is about how many sites one request carries (the receiver takes 8 MiB), and
// a file is never split across requests.
const batchSites = 4000

// Publish sends a build's site table to the gateway's receiver (its --otlp-listen address,
// loopback), replacing the table the version had. sites must be in file order, as
// BuildSites answers them.
func Publish(ctx context.Context, receiver, service, version, revision string, sites []rewrite.Site) error {
	u := strings.TrimSuffix(receiver, "/")
	if !strings.Contains(u, "://") {
		u = "http://" + u
	}
	first := true
	for len(sites) > 0 || first {
		n := min(batchSites, len(sites))
		for n < len(sites) && sites[n].File == sites[n-1].File {
			n++
		}
		if err := post(ctx, u+"/v1/sites", map[string]any{"service": service, "version": version, "revision": revision, "reset": first, "sites": sites[:n]}); err != nil {
			return err
		}
		sites, first = sites[n:], false
	}
	return nil
}

func post(ctx context.Context, url string, v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := (&http.Client{Timeout: time.Minute}).Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		return fmt.Errorf("the gateway answered %s: %s", res.Status, strings.TrimSpace(string(b)))
	}
	return nil
}

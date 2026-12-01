// Package httpcache keeps local copies of HTTP documents and refreshes them with their
// ETag, so a sync downloads a document again only when it changed. The advisory feeds
// (src/advisory) and the registry readers of the dependency watch (src/depwatch) use it.
//
// A copy of the source named n lives in a directory as two files: <n>.data, the body,
// and <n>.json, its Meta.
package httpcache

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/internal/atomicfile"
)

// Source is one document to keep: its file name in the directory, where to ask for it,
// a mirror to ask when URL fails (optional), and the User-Agent to send.
type Source struct {
	Name   string
	URL    string
	Mirror string
	Agent  string
}

// Meta is what <name>.json says about the copy in <name>.data.
type Meta struct {
	URL     string `json:"url"`
	ETag    string `json:"etag"`
	Changed int64  `json:"changed_ts"` // when the copy was downloaded, microseconds
	Fetched int64  `json:"fetched_ts"` // when the source was last asked, microseconds
	Bytes   int64  `json:"bytes"`
}

// The statuses of a Copy.
const (
	OK        = "ok"
	Unchanged = "unchanged"
	Failed    = "failed"
)

// Copy is a source's local copy after a fetch.
type Copy struct {
	Path   string // the data file; empty when there is no copy at all
	Meta   Meta
	Status string // OK, Unchanged or Failed
	Err    error
}

// FileName is the source's file name in the directory, without extension.
func FileName(s Source) string {
	return strings.NewReplacer(":", "_", "/", "_", "\\", "_", "..", "_").Replace(s.Name)
}

// Local returns the copy kept for s, if any, without asking the network.
func Local(dir string, s Source) (Copy, bool) {
	base := filepath.Join(dir, FileName(s))
	b, err := os.ReadFile(base + ".json")
	if err != nil {
		return Copy{}, false
	}
	var m Meta
	if json.Unmarshal(b, &m) != nil || (m.URL != s.URL && (s.Mirror == "" || m.URL != s.Mirror)) {
		return Copy{}, false
	}
	if _, err := os.Stat(base + ".data"); err != nil {
		return Copy{}, false
	}
	return Copy{Path: base + ".data", Meta: m, Status: Unchanged}, true
}

// Fetch downloads s into dir, asking with the ETag of the copy kept there. A 304 keeps the
// copy (Unchanged); any failure keeps it too (Failed, with the error), so a sync never
// loses a document it read before. Only a canceled context returns an error. When URL
// fails and s has a Mirror, the mirror is asked next; the copy records which one answered.
// A nil client is http.DefaultClient.
func Fetch(ctx context.Context, client *http.Client, dir string, s Source, now time.Time) (Copy, error) {
	if client == nil {
		client = http.DefaultClient
	}
	old, have := Local(dir, s)
	got, err := download(ctx, client, dir, s, s.URL, etagFor(old, have, s.URL), have, now)
	if err == nil {
		return got, nil
	}
	if s.Mirror != "" && ctx.Err() == nil {
		got, merr := download(ctx, client, dir, s, s.Mirror, etagFor(old, have, s.Mirror), have, now)
		if merr == nil {
			return got, nil
		}
		err = fmt.Errorf("%w; mirror: %w", err, merr)
	}
	if ctx.Err() != nil {
		return Copy{}, ctx.Err()
	}
	old.Status, old.Err = Failed, err
	if !have {
		old.Path = ""
	}
	return old, nil
}

// etagFor is the ETag to ask url with: the kept copy's, when that copy came from url.
func etagFor(c Copy, have bool, url string) string {
	if have && c.Meta.URL == url {
		return c.Meta.ETag
	}
	return ""
}

// download asks url for s and keeps what it answers in dir, recording url as its source.
func download(ctx context.Context, client *http.Client, dir string, s Source, url, etag string, have bool, now time.Time) (Copy, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Copy{}, err
	}
	if s.Agent != "" {
		req.Header.Set("User-Agent", s.Agent)
	}
	if have && etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := client.Do(req)
	if err != nil {
		return Copy{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	base := filepath.Join(dir, FileName(s))
	switch {
	case resp.StatusCode == http.StatusNotModified && have:
		c, _ := Local(dir, s)
		c.Meta.Fetched = now.UnixMicro()
		return c, writeMeta(base, c.Meta)
	case resp.StatusCode != http.StatusOK:
		return Copy{}, fmt.Errorf("%s: %s", url, resp.Status)
	}
	var n int64
	err = atomicfile.WriteFunc(base+".data", func(w io.Writer) error {
		var err error
		if n, err = io.Copy(w, resp.Body); err == nil && resp.ContentLength > 0 && n != resp.ContentLength {
			err = fmt.Errorf("%s: got %d of %d bytes", url, n, resp.ContentLength)
		}
		return err
	})
	if err != nil {
		return Copy{}, err
	}
	m := Meta{URL: url, ETag: resp.Header.Get("ETag"), Changed: now.UnixMicro(), Fetched: now.UnixMicro(), Bytes: n}
	return Copy{Path: base + ".data", Meta: m, Status: OK}, writeMeta(base, m)
}

func writeMeta(base string, m Meta) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return atomicfile.Write(base+".json", b)
}

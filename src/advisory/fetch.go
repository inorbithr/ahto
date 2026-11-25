package advisory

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
)

// cached is what feeds/<name>.json says about the copy in feeds/<name>.data.
type cached struct {
	URL     string `json:"url"`
	ETag    string `json:"etag"`
	Changed int64  `json:"changed_ts"` // when the copy was downloaded, microseconds
	Fetched int64  `json:"fetched_ts"` // when the feed was last asked, microseconds
	Bytes   int64  `json:"bytes"`
}

// copyOf is a feed's local copy after a fetch.
type copyOf struct {
	path   string // the data file; empty when there is no copy at all
	meta   cached
	status string // ok, unchanged or failed
	err    error
}

// fileName is the feed's file name under feeds/, without extension.
func fileName(f Feed) string {
	return strings.NewReplacer(":", "_", "/", "_", "\\", "_", "..", "_").Replace(f.Name)
}

// local returns the copy kept for f, if any, without asking the network.
func local(dir string, f Feed) (copyOf, bool) {
	base := filepath.Join(dir, fileName(f))
	b, err := os.ReadFile(base + ".json")
	if err != nil {
		return copyOf{}, false
	}
	var m cached
	if json.Unmarshal(b, &m) != nil || (m.URL != f.URL && (f.Mirror == "" || m.URL != f.Mirror)) {
		return copyOf{}, false
	}
	if _, err := os.Stat(base + ".data"); err != nil {
		return copyOf{}, false
	}
	return copyOf{path: base + ".data", meta: m, status: "unchanged"}, true
}

// fetch downloads f into dir, asking with the ETag of the copy kept there. A 304 keeps the
// copy (unchanged); any failure keeps it too (failed, with the error), so a sync never
// loses a feed it read before. Only a canceled context fails the sync itself. When URL
// fails and f has a Mirror, the mirror is asked next; the copy records which one answered.
func fetch(ctx context.Context, client *http.Client, dir string, f Feed, now time.Time) (copyOf, error) {
	old, have := local(dir, f)
	got, err := download(ctx, client, dir, f, f.URL, etagFor(old, have, f.URL), have, now)
	if err == nil {
		return got, nil
	}
	if f.Mirror != "" && ctx.Err() == nil {
		got, merr := download(ctx, client, dir, f, f.Mirror, etagFor(old, have, f.Mirror), have, now)
		if merr == nil {
			return got, nil
		}
		err = fmt.Errorf("%w; mirror: %w", err, merr)
	}
	if ctx.Err() != nil {
		return copyOf{}, ctx.Err()
	}
	old.status, old.err = "failed", err
	if !have {
		old.path = ""
	}
	return old, nil
}

// etagFor is the ETag to ask url with: the kept copy's, when that copy came from url.
func etagFor(c copyOf, have bool, url string) string {
	if have && c.meta.URL == url {
		return c.meta.ETag
	}
	return ""
}

// download asks url for f and keeps what it answers in dir, recording url as its source.
func download(ctx context.Context, client *http.Client, dir string, f Feed, url, etag string, have bool, now time.Time) (copyOf, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return copyOf{}, err
	}
	req.Header.Set("User-Agent", "ahto-advisory-sync")
	if have && etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := client.Do(req)
	if err != nil {
		return copyOf{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	base := filepath.Join(dir, fileName(f))
	switch {
	case resp.StatusCode == http.StatusNotModified && have:
		c, _ := local(dir, f)
		c.meta.Fetched = now.UnixMicro()
		return c, writeMeta(base, c.meta)
	case resp.StatusCode != http.StatusOK:
		return copyOf{}, fmt.Errorf("%s: %s", url, resp.Status)
	}
	tmp, err := os.CreateTemp(dir, fileName(f)+".*.part")
	if err != nil {
		return copyOf{}, err
	}
	n, err := io.Copy(tmp, resp.Body)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil && resp.ContentLength > 0 && n != resp.ContentLength {
		err = fmt.Errorf("%s: got %d of %d bytes", url, n, resp.ContentLength)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), base+".data")
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return copyOf{}, err
	}
	m := cached{URL: url, ETag: resp.Header.Get("ETag"), Changed: now.UnixMicro(), Fetched: now.UnixMicro(), Bytes: n}
	return copyOf{path: base + ".data", meta: m, status: "ok"}, writeMeta(base, m)
}

func writeMeta(base string, m cached) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp := base + ".json.part"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, base+".json")
}

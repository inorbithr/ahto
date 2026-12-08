package source

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/protocol"
)

// rawPath is where the raw surface is mounted unless the config says otherwise.
const rawPath = "/raw/v1/"

// immutable is the Cache-Control of an answer that never changes: it is named by object
// or commit id.
const immutable = "public, max-age=31536000, immutable"

// rawSurface serves the bytes of a blob: GET /raw/v1/<repo>/blob/<oid>[?path=<path>].
// The path only picks the content type.
func (s *Server) rawSurface() protocol.Surface {
	return protocol.NewSurface("raw", rawPath, func(*protocol.Gateway) http.Handler { return http.HandlerFunc(s.raw) })
}

func (s *Server) raw(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		protocol.Problem{Status: http.StatusMethodNotAllowed, Code: "method_not_allowed", Message: "the route does not take " + r.Method}.Write(w)
		return
	}
	// The handler sees <repo>/blob/<oid>, with or without the leading slash.
	rest := strings.TrimPrefix(r.URL.EscapedPath(), "/")
	i := strings.LastIndex(rest, "/blob/")
	if i <= 0 {
		protocol.FromError(status.Error(codes.NotFound, "the path is not /raw/v1/<repo>/blob/<oid>")).Write(w)
		return
	}
	repo, err := url.PathUnescape(rest[:i])
	if err != nil {
		protocol.FromError(status.Error(codes.InvalidArgument, "the repository in the path is not escaped right")).Write(w)
		return
	}
	oid, _, err := git.ParseOID(rest[i+len("/blob/"):])
	if err != nil {
		protocol.FromError(status.Errorf(codes.InvalidArgument, "the blob in the path is not a full object id: %v", err)).Write(w)
		return
	}
	etag := `"` + string(oid) + `"`
	if matchETag(r.Header.Get("If-None-Match"), etag) {
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", immutable)
		w.WriteHeader(http.StatusNotModified)
		return
	}
	data, err := s.blob(r.Context(), repo, oid)
	if err != nil {
		protocol.FromError(err).Write(w)
		return
	}
	h := w.Header()
	h.Set("Content-Type", contentType(r.URL.Query().Get("path"), data))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cache-Control", immutable)
	h.Set("ETag", etag)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

// maxText and maxLines are the most text GetFile puts in an answer; the rest is at
// raw_url, or in the next answer from next_start_line.
const (
	maxText  = 256 << 10
	maxLines = 2000
)

// fileText is lines start to end of data (from 1, both included, 0 for the first or the
// last), at most maxLines whole lines and maxText bytes. With match, only the lines it
// matches, each after its number and a colon as grep -n prints them. next is the line
// after the last one given when a cap stopped it, else 0. Data
// with a NUL in its first 8000 bytes is binary and has no text, as git decides.
func fileText(data []byte, start, end int, match *regexp.Regexp) (text string, binary bool, total int32, next int32) {
	if bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0 {
		return "", true, 0, 0
	}
	lines := bytes.SplitAfter(data, []byte("\n"))
	if n := len(lines); len(lines[n-1]) == 0 {
		lines = lines[:n-1]
	}
	start = max(start, 1)
	if end < 1 || end > len(lines) {
		end = len(lines)
	}
	var b strings.Builder
	given := 0
	for i := start; i <= end; i++ {
		line := lines[i-1]
		var num string
		if match != nil {
			if !match.Match(bytes.TrimRight(line, "\r\n")) {
				continue
			}
			num = strconv.Itoa(i) + ":"
		}
		if given == maxLines || b.Len()+len(num)+len(line) > maxText {
			return b.String(), false, int32(len(lines)), int32(i) //nolint:gosec // a blob has fewer lines than int32
		}
		b.WriteString(num)
		b.Write(line)
		given++
	}
	return b.String(), false, int32(len(lines)), 0 //nolint:gosec // a blob has fewer lines than int32
}

// blob reads a blob of a repository through the repository's held cat-file stream.
func (s *Server) blob(ctx context.Context, repo string, oid git.OID) ([]byte, error) {
	st, release, err := s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	row, err := st.catalog.Select(repo, "repo")
	release()
	if err != nil {
		return nil, repoStatus(err, repo)
	}
	if row.RemovedRun != nil {
		return nil, removedStatus(row, repo)
	}
	dir, err := st.engine.MirrorDir(row.RepoID)
	if err != nil {
		return nil, StatusOf(err)
	}
	var data []byte
	for attempt := 0; ; attempt++ {
		data, err = s.blobs.read(ctx, s, row.RepoID, dir, oid)
		if err == nil || errors.Is(err, errNotBlob) || isMissing(err) || ctx.Err() != nil || attempt == 1 {
			break
		}
		// The stream failed (git ended, or ran past the git timeout): start a new one once.
		s.logger.Debug().Err(err).Str("repo", row.RepoID).Msg("source: cat-file stream failed; reopening")
	}
	switch {
	case err == nil:
		return data, nil
	case errors.Is(err, errNotBlob), isMissing(err):
		return nil, notFoundStatus("blob_not_found", fmt.Sprintf("%s is not a blob of %s", oid, row.DisplayName), map[string]string{"repo": repo, "oid": string(oid)})
	}
	return nil, StatusOf(err)
}

var errNotBlob = errors.New("not a blob")

// isMissing is the error of a cat-file stream for an object it does not have; the
// stream stays open after it.
func isMissing(err error) bool {
	return err != nil && (strings.HasSuffix(err.Error(), " is missing") || strings.HasSuffix(err.Error(), " is ambiguous"))
}

// blobs are the held cat-file streams, one per repository. A stream answers one call at
// a time.
type blobs struct {
	mu   sync.Mutex
	held map[string]*heldStream
}

type heldStream struct {
	mu     sync.Mutex
	dir    string
	stream *git.Stream
	closed bool
	// last is when a read last finished; timer closes the stream once it is older than
	// heldIdle (#1182). Both are guarded by mu, which a read holds for its whole round, so
	// the stream is never closed while it is in use.
	last  time.Time
	timer *time.Timer
}

// heldIdle is how long a held cat-file stream may sit unused before it is closed; the next
// read opens a new one. An idle git held 5 to 340 MB each, about 1 GB on a 7-repository
// lake (#1182). A variable so tests can shorten it.
var heldIdle = time.Minute

// expire closes the stream when it has been idle for heldIdle, else waits out the rest.
func (h *heldStream) expire() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.stream == nil {
		return
	}
	if rest := heldIdle - time.Since(h.last); rest > 0 {
		h.timer.Reset(rest)
		return
	}
	_ = h.stream.Close()
	h.stream = nil
}

// touch records the end of a read and arms the idle timer. The caller holds mu.
func (h *heldStream) touch() {
	h.last = time.Now()
	if h.stream == nil {
		return
	}
	if h.timer == nil {
		h.timer = time.AfterFunc(heldIdle, h.expire)
		return
	}
	h.timer.Reset(heldIdle)
}

func (b *blobs) get(repo string) *heldStream {
	b.mu.Lock()
	defer b.mu.Unlock()
	h, ok := b.held[repo]
	if !ok {
		h = &heldStream{}
		b.held[repo] = h
	}
	return h
}

// reset closes every held stream; the next read opens a new one.
func (b *blobs) reset() {
	b.mu.Lock()
	old := b.held
	b.held = map[string]*heldStream{}
	b.mu.Unlock()
	for _, h := range old {
		h.mu.Lock()
		h.closed = true
		if h.timer != nil {
			h.timer.Stop()
		}
		if h.stream != nil {
			_ = h.stream.Close()
			h.stream = nil
		}
		h.mu.Unlock()
	}
}

// read is the bytes of a blob. Any error but a missing object closes the stream.
func (b *blobs) read(ctx context.Context, s *Server, repo, dir string, oid git.OID) ([]byte, error) {
	var h *heldStream
	for {
		h = b.get(repo)
		h.mu.Lock()
		if !h.closed {
			break
		}
		// reset ran between get and the lock: take the stream of the new map.
		h.mu.Unlock()
	}
	defer h.mu.Unlock()
	defer h.touch()
	if h.stream == nil || h.dir != dir {
		if h.stream != nil {
			_ = h.stream.Close()
		}
		st, err := s.runner.OpenStream(s.ctx, dir)
		if err != nil {
			h.stream = nil
			return nil, err
		}
		h.stream, h.dir = st, dir
	}
	var data []byte
	err := h.stream.Each(ctx, slices.Values([]git.OID{oid}), func(info git.ObjectInfo) bool { return info.Type == "blob" },
		func(info git.ObjectInfo, b []byte) error {
			if info.Type != "blob" {
				return errNotBlob
			}
			data = bytes.Clone(b)
			if data == nil {
				data = []byte{}
			}
			return nil
		})
	if err != nil && !errors.Is(err, errNotBlob) && !isMissing(err) {
		_ = h.stream.Close()
		h.stream = nil
	}
	return data, err
}

// matchETag is whether an If-None-Match header names etag.
func matchETag(header, etag string) bool {
	for t := range strings.SplitSeq(header, ",") {
		t = strings.TrimPrefix(strings.TrimSpace(t), "W/")
		if t == "*" || t == etag {
			return true
		}
	}
	return false
}

// served are the content types /raw sends as they are: none of them runs script in the
// page of the gateway. Everything else is text/plain when it is UTF-8, else
// application/octet-stream, so a blob of HTML or SVG never renders as such.
var served = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true, "image/avif": true,
	"image/bmp": true, "image/x-icon": true, "image/vnd.microsoft.icon": true,
	"application/pdf": true, "application/wasm": true, "application/zip": true, "application/gzip": true,
}

// contentType is the type /raw sends for a blob: from the extension of path, else from
// its first bytes, limited to the served types.
func contentType(p string, data []byte) string {
	t := mime.TypeByExtension(path.Ext(p))
	if t == "" {
		t = http.DetectContentType(data)
	}
	base, _, _ := mime.ParseMediaType(t)
	switch {
	case served[base], strings.HasPrefix(base, "audio/"), strings.HasPrefix(base, "video/"):
		return base
	case utf8.Valid(data):
		return "text/plain; charset=utf-8"
	}
	return "application/octet-stream"
}

package bundle

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/inorbithr/ahto/src/internal/digest"
	"github.com/inorbithr/ahto/src/objstore"
)

// Cache headers: an object is named by its content, so it never changes; the manifest of an
// id is written once; only the pointer moves, so it is cached briefly.
const (
	cacheImmutable = "public, max-age=31536000, immutable"
	cachePointer   = "public, max-age=60"
)

// Publisher uploads one bundle.
type Publisher struct {
	Client *objstore.Client
	Key    ed25519.PrivateKey
	// Dir is the lake directory the manifest was built from.
	Dir string
	// Prefix and ID place the bundle: <Prefix>/<ID>/manifest.json and <Prefix>/latest.json.
	Prefix, ID string
	// Jobs is how many objects go up at once; 0 is 4.
	Jobs int
	// Out gets one plain line per object and per document; nil is silent.
	Out io.Writer
	// Now stamps latest.json; nil is time.Now. Tests set it for a fixed PublishedAt (the same
	// injection the Now field of source, depwatch and task uses).
	Now func() time.Time

	mu sync.Mutex
}

// Result counts what a publish did.
type Result struct {
	Uploaded, Skipped   int
	BytesUp, BytesSkipt int64
}

func (p *Publisher) line(format string, a ...any) {
	if p.Out == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	_, _ = fmt.Fprintf(p.Out, format+"\n", a...)
}

// Publish uploads the objects of m that the bucket does not have, then the manifest and its
// signature, then latest.json. The first object that fails stops the run and nothing after
// the objects is written, so latest.json never points at a bundle with a missing file. A
// run that stops is resumed by running it again: the objects already there are skipped.
func (p *Publisher) Publish(ctx context.Context, m Manifest) (Result, error) {
	if p.Key == nil {
		return Result{}, errors.New("bundle: a signing key is required")
	}
	prefix, err := Prefix(p.Prefix)
	if err != nil {
		return Result{}, err
	}
	if p.ID == "" || filepath.Base(p.ID) != p.ID || p.ID == "." || p.ID == ".." {
		return Result{}, fmt.Errorf("bundle: id %q must be one path segment", p.ID)
	}
	body, err := m.Encode()
	if err != nil {
		return Result{}, err
	}
	sig, err := Sign(p.Key, DomainManifest, body)
	if err != nil {
		return Result{}, err
	}
	res, err := p.objects(ctx, m)
	if err != nil {
		return res, err
	}
	base := prefix + "/" + p.ID + "/"
	if err := p.put(ctx, base+"manifest.json", body, nil); err != nil {
		return res, err
	}
	if err := p.put(ctx, base+"manifest.sig", sig, nil); err != nil {
		return res, err
	}
	now := time.Now
	if p.Now != nil {
		now = p.Now
	}
	latest, err := SignLatest(p.Key, Latest{
		Kind: KindLatest, V: V, Name: m.Name, ID: p.ID, Manifest: base + "manifest.json",
		ManifestSHA256: digest.Hex(digest.Full, body), BytesTotal: m.BytesTotal, PublishedAt: now().UTC(),
	})
	if err != nil {
		return res, err
	}
	if err := p.put(ctx, prefix+"/latest.json", latest, &objstore.PutOptions{CacheControl: cachePointer}); err != nil {
		return res, err
	}
	p.line("published %s/%s: %d objects uploaded, %d already there", prefix, p.ID, res.Uploaded, res.Skipped)
	return res, nil
}

func (p *Publisher) put(ctx context.Context, key string, data []byte, o *objstore.PutOptions) error {
	opts := objstore.PutOptions{ContentType: "application/json", CacheControl: cacheImmutable}
	if o != nil {
		opts.CacheControl = o.CacheControl
	}
	open := func() (io.ReadCloser, error) { return io.NopCloser(bytesReader(data)), nil }
	if err := p.Client.Put(ctx, key, int64(len(data)), digest.Hex(digest.Full, data), open, opts); err != nil {
		return err
	}
	p.line("put   %s", key)
	return nil
}

// objects uploads each distinct content once, a few at a time, and fails on the first error.
func (p *Publisher) objects(ctx context.Context, m Manifest) (Result, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := p.Jobs
	if jobs <= 0 {
		jobs = 4
	}
	seen := map[string]bool{}
	var todo []File
	for _, f := range m.Files {
		if !seen[f.SHA256] {
			seen[f.SHA256] = true
			todo = append(todo, f)
		}
	}
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		res   Result
		first error
		next  = make(chan File)
	)
	fail := func(err error) {
		mu.Lock()
		if first == nil {
			first = err
			cancel()
		}
		mu.Unlock()
	}
	for range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for f := range next {
				skipped, err := p.object(ctx, f)
				if err != nil {
					fail(err)
					continue
				}
				mu.Lock()
				if skipped {
					res.Skipped++
					res.BytesSkipt += f.Bytes
				} else {
					res.Uploaded++
					res.BytesUp += f.Bytes
				}
				mu.Unlock()
			}
		}()
	}
feed:
	for _, f := range todo {
		select {
		case next <- f:
		case <-ctx.Done():
			break feed
		}
	}
	close(next)
	wg.Wait()
	if first != nil {
		return res, first
	}
	return res, ctx.Err()
}

// object puts one file under its content key, unless the bucket has it at the right size.
func (p *Publisher) object(ctx context.Context, f File) (skipped bool, err error) {
	key := ObjectKey(f.SHA256)
	exists, size, err := p.Client.Head(ctx, key)
	if err != nil {
		return false, err
	}
	if exists && size == f.Bytes {
		p.line("skip  %s  %s", key, f.Path)
		return true, nil
	}
	open := func() (io.ReadCloser, error) { return os.Open(filepath.Join(p.Dir, filepath.FromSlash(f.Path))) }
	err = p.Client.Put(ctx, key, f.Bytes, f.SHA256, open, objstore.PutOptions{
		ContentType: "application/octet-stream", CacheControl: cacheImmutable, IfAbsent: !exists,
	})
	switch {
	case errors.Is(err, objstore.ErrExists):
		p.line("skip  %s  %s", key, f.Path)
		return true, nil
	case err != nil:
		return false, fmt.Errorf("%s: %w", f.Path, err)
	}
	p.line("put   %s  %s  %d bytes", key, f.Path, f.Bytes)
	return false, nil
}

// Describe prints what Publish would upload, without touching the network.
func Describe(w io.Writer, m Manifest, prefix, id string) {
	_, _ = fmt.Fprintf(w, "dry run: bundle %s as %s/%s, %d files, %d bytes, nothing sent\n", m.Name, prefix, id, len(m.Files), m.BytesTotal)
	seen := map[string]bool{}
	for _, f := range m.Files {
		if seen[f.SHA256] {
			continue
		}
		seen[f.SHA256] = true
		_, _ = fmt.Fprintf(w, "would put  %s  %s  %d bytes\n", ObjectKey(f.SHA256), f.Path, f.Bytes)
	}
	_, _ = fmt.Fprintf(w, "would put  %s/%s/manifest.json\nwould put  %s/%s/manifest.sig\nwould put  %s/latest.json  (last)\n", prefix, id, prefix, id, prefix)
}

func bytesReader(b []byte) io.Reader { return bytes.NewReader(b) }

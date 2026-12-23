package bundle

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/inorbithr/ahto/src/filelock"
	"github.com/inorbithr/ahto/src/internal/atomicfile"
	"github.com/inorbithr/ahto/src/internal/digest"
	"github.com/inorbithr/ahto/src/internal/diskfree"
	"github.com/inorbithr/ahto/src/internal/loopback"
	"github.com/inorbithr/ahto/src/internal/redirect"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/retry"
)

// Limits on what a reader accepts before it has verified anything.
const (
	maxDocument = 256 << 20 // manifest.json; a lake of millions of files still fits
	maxLatest   = 1 << 20
	maxSig      = 1 << 16

	// lockWait is how long a fetch waits for another fetch into the same directory.
	lockWait = 30 * time.Minute
)

// Fetcher is the reader side of a bundle: it reads latest.json, checks it and the manifest
// against the trusted keys, downloads every file into a staging directory beside Dest,
// verifies the staged lake, and only then renames it into place. A failure at any step
// removes the staging directory and leaves Dest as it was.
type Fetcher struct {
	// Base is the public base URL, https://lake.ahto.dev. Plain http is accepted for a
	// loopback address only.
	Base string
	// Prefix is the bucket prefix whose latest.json is read, for example ahto.
	Prefix string
	// Trusted are the public keys a signature must check against.
	Trusted []ed25519.PublicKey
	// Dest is the lake directory the bundle is installed as.
	Dest string
	// Jobs is how many files download at once; 0 is 4.
	Jobs int
	// Attempts is how many times one request or file is tried; 0 is 3.
	Attempts int
	Client   *http.Client
	// Sleep waits between attempts; nil waits on a timer that ends with ctx (src/retry).
	Sleep func(time.Duration)
	// Free reports the bytes free on the volume that holds dir; nil asks the system. A
	// system that does not say skips the disk check.
	Free func(dir string) (free uint64, ok bool)
	// Pin, when set, is the ManifestSHA256 a Preview showed: Fetch refuses to install a
	// different manifest, so what the caller agreed to is what lands.
	Pin string
	// Out gets one plain line per step; nil is silent.
	Out io.Writer

	mu sync.Mutex
}

// FetchResult says what a fetch installed.
type FetchResult struct {
	Latest   Latest
	Manifest Manifest
	Files    int
	Bytes    int64
	Dest     string
}

func (f *Fetcher) line(format string, a ...any) {
	if f.Out == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	_, _ = fmt.Fprintf(f.Out, format+"\n", a...)
}

// spaceMargin is the share of the download kept free on top of it: the staged lake is
// opened and checked before it is installed.
const spaceMargin = 10 // percent; see needed

// needed is the free space a download of bytes wants: the bytes plus a tenth.
func needed(bytes int64) uint64 {
	return uint64(bytes) + uint64(bytes)/10 //nolint:gosec // callers pass a positive count
}

// checkSpace refuses early when the volume that holds the staging directory (and so the
// installed lake) cannot take the bundle, instead of failing partway through the download.
func (f *Fetcher) checkSpace(dir string, bytes int64) error {
	free := f.Free
	if free == nil {
		free = diskfree.Free
	}
	avail, ok := free(dir)
	if !ok || bytes <= 0 {
		return nil
	}
	need := needed(bytes)
	if avail < need {
		return fmt.Errorf("bundle: not enough free disk space in %s: the bundle needs %d bytes (with %d%% headroom), %d are free; free some space or use --dir on a larger volume", dir, need, spaceMargin, avail)
	}
	return nil
}

func (f *Fetcher) retry() retry.Policy { return retry.Policy{Attempts: f.Attempts, Sleep: f.Sleep} }

func (f *Fetcher) client() *http.Client {
	c := f.Client
	if c == nil {
		c = &http.Client{Timeout: 10 * time.Minute}
	}
	// A bucket may sit behind a CDN on another host: any host, but https (or this machine).
	p := redirect.Policy{AnyHost: true, Scheme: func(u *url.URL) error {
		if err := checkScheme(u); err != nil {
			return fmt.Errorf("bundle: refusing a redirect: %w", err)
		}
		return nil
	}}
	return p.Client(c)
}

// keyURL is the public URL of a bucket key.
func (f *Fetcher) keyURL(key string) (string, error) {
	u, err := url.Parse(strings.TrimRight(f.Base, "/"))
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("bundle: %q is not a base URL", f.Base)
	}
	if err := checkScheme(u); err != nil {
		return "", err
	}
	return u.String() + "/" + key, nil
}

// checkScheme is the one rule for every URL a fetch touches, the base and each redirect:
// https, or http to this machine only.
func checkScheme(u *url.URL) error {
	if !loopback.HTTPSOrLocal(u) {
		return fmt.Errorf("bundle: the base URL must be https (http is only for 127.0.0.1), got %q", u.Scheme)
	}
	return nil
}

// get reads one document of at most limit bytes, retrying a network error or a 5xx.
func (f *Fetcher) get(ctx context.Context, key string, limit int64) ([]byte, error) {
	var b []byte
	err := f.retry().Do(ctx, func() (bool, error) {
		err := f.open(ctx, key, func(r io.Reader) error {
			var err error
			b, err = io.ReadAll(io.LimitReader(r, limit+1))
			return err
		})
		if err == nil && int64(len(b)) > limit {
			return false, fmt.Errorf("bundle: %s is larger than %d bytes", key, limit)
		}
		return err != nil && retryable(err), err
	})
	return b, err
}

// statusError is an HTTP answer that is not 200.
type statusError struct {
	key  string
	code int
}

func (e statusError) Error() string { return fmt.Sprintf("bundle: GET %s: HTTP %d", e.key, e.code) }

func retryable(err error) bool {
	var s statusError
	if errors.As(err, &s) {
		return s.code >= 500 || s.code == http.StatusTooManyRequests
	}
	return !errors.Is(err, context.Canceled)
}

// open GETs key and hands the body to read.
func (f *Fetcher) open(ctx context.Context, key string, read func(io.Reader) error) error {
	u, err := f.keyURL(key)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	resp, err := f.client().Do(req) //nolint:gosec // the URL is the base the user named plus a key from a signed manifest
	if err != nil {
		return fmt.Errorf("bundle: GET %s: %w", key, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return statusError{key, resp.StatusCode}
	}
	return read(resp.Body)
}

// Fetch downloads and installs the newest bundle of the prefix.
func (f *Fetcher) Fetch(ctx context.Context) (res FetchResult, err error) {
	if len(f.Trusted) == 0 {
		return res, errNoKey
	}
	prefix, err := Prefix(f.Prefix)
	if err != nil {
		return res, err
	}
	if f.Dest == "" {
		return res, errors.New("bundle: a destination directory is required")
	}
	dest, err := filepath.Abs(f.Dest)
	if err != nil {
		return res, err
	}
	res.Dest = dest
	parent := filepath.Dir(dest)
	if err = os.MkdirAll(parent, 0o750); err != nil {
		return res, err
	}
	// One fetch per destination at a time, from the first request to the install.
	lockf, err := os.OpenFile(filepath.Join(parent, ".fetch-"+filepath.Base(dest)+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return res, err
	}
	defer func() { _ = lockf.Close() }() // closing releases the lock
	if err = filelock.Lock(ctx, lockf, lockWait); err != nil {
		return res, fmt.Errorf("bundle: another fetch into %s is running: %w", dest, err)
	}
	latest, m, err := f.resolve(ctx, prefix)
	if err != nil {
		return res, err
	}
	if f.Pin != "" && latest.ManifestSHA256 != f.Pin {
		return res, fmt.Errorf("bundle: latest.json moved to %s since it was previewed; nothing was downloaded, run it again", latest.ID)
	}
	res.Latest, res.Manifest = latest, m
	f.line("bundle %s (%s): %d files, %d bytes", m.Name, latest.ID, len(m.Files), m.BytesTotal)

	if err = f.checkSpace(parent, m.BytesTotal); err != nil {
		return res, err
	}
	stage, err := os.MkdirTemp(parent, ".fetch-"+filepath.Base(dest)+"-")
	if err != nil {
		return res, err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(stage)
		}
	}()
	if err = f.download(ctx, stage, m); err != nil {
		return res, err
	}
	f.line("verify the staged lake")
	if err = verifyStaged(ctx, stage); err != nil {
		return res, err
	}
	if err = install(ctx, stage, dest); err != nil {
		return res, err
	}
	res.Files, res.Bytes = len(m.Files), m.BytesTotal
	f.line("installed %s", dest)
	return res, nil
}

// Preview reads and verifies latest.json and the manifest it points at, exactly as Fetch
// does, and downloads and installs nothing: the caller learns what a Fetch would install
// (name, files, bytes) before any object is requested. It takes no lock and writes nothing.
func (f *Fetcher) Preview(ctx context.Context) (FetchResult, error) {
	var res FetchResult
	if len(f.Trusted) == 0 {
		return res, errNoKey
	}
	prefix, err := Prefix(f.Prefix)
	if err != nil {
		return res, err
	}
	res.Latest, res.Manifest, err = f.resolve(ctx, prefix)
	if err == nil {
		res.Files, res.Bytes = len(res.Manifest.Files), res.Manifest.BytesTotal
	}
	return res, err
}

var errNoKey = errors.New("bundle: no trusted key; name the publisher's public key")

// resolve is the verified read both Fetch and Preview start with: latest.json against the
// trusted keys, then the manifest against latest.json's hash and its own signature.
func (f *Fetcher) resolve(ctx context.Context, prefix string) (Latest, Manifest, error) {
	raw, err := f.get(ctx, prefix+"/latest.json", maxLatest)
	if err != nil {
		return Latest{}, Manifest{}, err
	}
	latest, err := VerifyLatest(f.Trusted, raw)
	if err != nil {
		return Latest{}, Manifest{}, err
	}
	mkey, err := manifestKey(prefix, latest)
	if err != nil {
		return Latest{}, Manifest{}, err
	}
	m, err := f.manifest(ctx, mkey, latest)
	return latest, m, err
}

// manifestKey is where the signed pointer says the manifest is, held to the prefix.
func manifestKey(prefix string, l Latest) (string, error) {
	if !strings.HasPrefix(l.Manifest, prefix+"/") || path.Clean(l.Manifest) != l.Manifest || !strings.HasSuffix(l.Manifest, "/manifest.json") {
		return "", fmt.Errorf("bundle: latest.json points at %q, outside %s/", l.Manifest, prefix)
	}
	return l.Manifest, nil
}

// manifest reads manifest.json, checks it against the hash in latest.json and its
// signature, and checks that it is a document this ahto reads.
func (f *Fetcher) manifest(ctx context.Context, key string, l Latest) (Manifest, error) {
	body, err := f.get(ctx, key, maxDocument)
	if err != nil {
		return Manifest{}, err
	}
	if got := digest.Hex(digest.Full, body); got != l.ManifestSHA256 {
		return Manifest{}, fmt.Errorf("bundle: manifest.json hashes to %s, latest.json says %s", got, l.ManifestSHA256)
	}
	sig, err := f.get(ctx, strings.TrimSuffix(key, ".json")+".sig", maxSig)
	if err != nil {
		return Manifest{}, err
	}
	if err := Verify(f.Trusted, DomainManifest, body, sig); err != nil {
		return Manifest{}, err
	}
	return ParseManifest(body)
}

// ParseManifest reads signed manifest bytes and refuses a document this ahto does not
// read: another kind, a newer version or lake format or schema, a path that leaves the
// lake, a malformed hash or a size total that is not the sum of the files.
func ParseManifest(body []byte) (Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(body, &m); err != nil {
		return Manifest{}, fmt.Errorf("bundle: manifest.json: %w", err)
	}
	if m.Kind != KindManifest || m.V < 1 || m.V > V {
		return Manifest{}, fmt.Errorf("bundle: manifest is %q v%d, not a bundle this ahto reads", m.Kind, m.V)
	}
	if m.StorageSchemaVersion > lake.SchemaVersion {
		return Manifest{}, fmt.Errorf("bundle: storage schema %d is newer than this ahto's %d; upgrade ahto", m.StorageSchemaVersion, lake.SchemaVersion)
	}
	if m.LakeFormat != lake.Format {
		return Manifest{}, fmt.Errorf("bundle: lake format %d is not %d, the one this ahto reads", m.LakeFormat, lake.Format)
	}
	var total int64
	seen := map[string]bool{}
	hasLakeManifest := false
	for _, f := range m.Files {
		if f.Path == "" || path.Clean(f.Path) != f.Path || strings.Contains(f.Path, `\`) || !filepath.IsLocal(filepath.FromSlash(f.Path)) {
			return Manifest{}, fmt.Errorf("bundle: file name %q leaves the lake", f.Path)
		}
		if seen[f.Path] {
			return Manifest{}, fmt.Errorf("bundle: %s is listed twice", f.Path)
		}
		seen[f.Path] = true
		if b, err := hex.DecodeString(f.SHA256); err != nil || len(b) != 32 || strings.ToLower(f.SHA256) != f.SHA256 {
			return Manifest{}, fmt.Errorf("bundle: %s has a malformed sha256", f.Path)
		}
		if f.Bytes < 0 {
			return Manifest{}, fmt.Errorf("bundle: %s has a negative size", f.Path)
		}
		total += f.Bytes
		hasLakeManifest = hasLakeManifest || f.Path == m.LakeManifest
	}
	if total != m.BytesTotal {
		return Manifest{}, fmt.Errorf("bundle: files add up to %d bytes, the manifest says %d", total, m.BytesTotal)
	}
	if !hasLakeManifest {
		return Manifest{}, fmt.Errorf("bundle: the lake manifest %q is not in the file list", m.LakeManifest)
	}
	return m, nil
}

// errBadObject marks a body that is not the file the manifest names.
var errBadObject = errors.New("bundle: the object is not the file the manifest names")

// download fetches every file of m into stage, a few at a time, and stops at the first
// failure.
func (f *Fetcher) download(ctx context.Context, stage string, m Manifest) error {
	root, err := os.OpenRoot(stage)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := f.Jobs
	if jobs <= 0 {
		jobs = 4
	}
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		first error
		next  = make(chan File)
	)
	for range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for file := range next {
				if err := f.file(ctx, root, file); err != nil {
					mu.Lock()
					if first == nil {
						first = err
						cancel()
					}
					mu.Unlock()
				}
			}
		}()
	}
feed:
	for _, file := range m.Files {
		select {
		case next <- file:
		case <-ctx.Done():
			break feed
		}
	}
	close(next)
	wg.Wait()
	if first != nil {
		return first
	}
	return ctx.Err()
}

// file downloads one file into the staging root and checks its size and sha256 as it
// streams. A bad body is deleted and tried again, then fails.
func (f *Fetcher) file(ctx context.Context, root *os.Root, file File) error {
	err := f.retry().Do(ctx, func() (bool, error) {
		err := f.openFile(ctx, root, file)
		if err != nil {
			_ = root.Remove(filepath.FromSlash(file.Path))
		}
		return err != nil && retryable(err), err
	})
	if err != nil {
		return fmt.Errorf("%s: %w", file.Path, err)
	}
	f.line("get   %s  %d bytes", file.Path, file.Bytes)
	return nil
}

func (f *Fetcher) openFile(ctx context.Context, root *os.Root, file File) error {
	name := filepath.FromSlash(file.Path)
	if dir := filepath.Dir(name); dir != "." {
		if err := root.MkdirAll(dir, 0o750); err != nil {
			return err
		}
	}
	return f.open(ctx, ObjectKey(file.SHA256), func(r io.Reader) error {
		out, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		sum, n, err := digest.Reader(io.TeeReader(io.LimitReader(r, file.Bytes+1), out))
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		switch {
		case err != nil:
			return err
		case n != file.Bytes:
			return fmt.Errorf("%w: %d bytes, the manifest says %d", errBadObject, n, file.Bytes)
		case sum != file.SHA256:
			return fmt.Errorf("%w: sha256 %s, the manifest says %s", errBadObject, sum, file.SHA256)
		}
		return nil
	})
}

// verifyStaged opens the staged lake and runs Lake.Verify on it.
func verifyStaged(ctx context.Context, dir string) error {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = dir
	l, err := lake.Open(ctx, s, lake.Read)
	if err != nil {
		return fmt.Errorf("bundle: the downloaded lake does not open: %w", err)
	}
	defer func() { _ = l.Close() }()
	if c := l.Verify(); len(c.Problems) > 0 {
		return fmt.Errorf("bundle: the downloaded lake does not verify: %s", strings.Join(c.Problems, "; "))
	}
	return nil
}

// swapDirs and rename are the system calls install uses; tests replace them to take the
// fallback path.
var (
	swapDirs = exchangeDirs
	rename   = renameInUse
)

// renameInUse is os.Rename that waits out a file another process holds for a moment on
// Windows (retry.Rename). It uses context.Background() so a cancel never cuts a swap or its
// rollback short.
func renameInUse(from, to string) error { return retry.Rename(context.Background(), from, to) }

// install puts the staged directory at dest. When dest exists the two are swapped in one
// step where the system can (so a reader never finds dest missing), else dest is moved
// aside and put back if the rename fails. The caller holds the destination's lock, so no
// other fetch changes dest meanwhile.
func install(ctx context.Context, stage, dest string) error {
	if err := lake.CarryForgotten(ctx, dest, stage); err != nil {
		return err
	}
	if _, err := os.Lstat(dest); err == nil {
		if swapDirs(stage, dest) == nil {
			_ = os.RemoveAll(stage) // it now holds the old lake
			syncParent(dest)
			return nil
		}
		var b [4]byte
		_, _ = rand.Read(b[:])
		old := dest + ".old-" + hex.EncodeToString(b[:])
		if err := rename(dest, old); err != nil {
			return err
		}
		if err := rename(stage, dest); err != nil {
			_ = rename(old, dest)
			return err
		}
		_ = os.RemoveAll(old)
		syncParent(dest)
		return nil
	}
	if err := rename(stage, dest); err != nil {
		return err
	}
	syncParent(dest)
	return nil
}

func syncParent(dest string) {
	if root, err := os.OpenRoot(filepath.Dir(dest)); err == nil {
		_ = atomicfile.SyncDir(root, ".")
		_ = root.Close()
	}
}

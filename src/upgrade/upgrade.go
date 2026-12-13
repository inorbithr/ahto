// Package upgrade finds ahto's newest release and puts it in place of a binary, the same
// steps scripts/get.sh takes: one archive per target named ahto-<os>-<arch>.tar.gz (a .zip
// for Windows, as scripts/get.ps1 reads it), checked
// against the release's SHA256SUMS before it is opened, and its binary moved over the old
// file so an ahto that is running keeps its file. `ahto upgrade` and the base service's CheckUpdate
// use it.
package upgrade

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"github.com/inorbithr/ahto/src/forge"
	"github.com/inorbithr/ahto/src/internal/datadir"
	"github.com/inorbithr/ahto/src/internal/loopback"
	"github.com/inorbithr/ahto/src/retry"
)

// Where the releases are: .github/workflows/release.yml publishes one for each tag v*.
const (
	API       = "https://api.github.com/repos/inorbithr/ahto"
	Downloads = "https://github.com/inorbithr/ahto/releases/download"
)

// Limits: SHA256SUMS is a few lines, a binary is well under the cap.
const (
	maxSums   = 1 << 20
	maxBinary = 1 << 30
)

// stableTag is a stable release, such as v0.1.2.
var stableTag = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

// releaseTag is a release version, such as v0.1.2, or an edge prerelease, v0.1.2-edge.3
// (RFC 0054). `git describe` versions of source builds (v0.1.2-3-gb937550, -dirty) are valid
// semver too, so semver alone cannot tell.
var releaseTag = regexp.MustCompile(`^v\d+\.\d+\.\d+(-edge\.\d+)?$`)

// IsRelease says whether version names a release, not a build from source.
func IsRelease(version string) bool { return releaseTag.MatchString(version) }

// IsStable says whether version is a stable release, vX.Y.Z, not an edge prerelease. What is
// offered as an update is stable only, until channel selection comes with RFC 0054.
func IsStable(version string) bool { return stableTag.MatchString(version) }

// Newer says whether latest is a later stable release than current. Either one not being a
// release, or latest being an edge prerelease, makes it false.
func Newer(current, latest string) bool {
	return IsRelease(current) && IsStable(latest) && semver.Compare(latest, current) > 0
}

// Asset is the release archive for a target, in Go's names: ahto-darwin-arm64.tar.gz, and
// ahto-windows-amd64.zip for Windows. It holds one file, ahto-darwin-arm64/ahto (ahto.exe
// on Windows); scripts/build.sh writes it, scripts/get.sh and scripts/get.ps1 read it.
func Asset(goos, goarch string) string {
	ext := ArchiveExt
	if goos == "windows" {
		ext = WindowsArchiveExt
	}
	return assetPrefix + "-" + goos + "-" + goarch + ext
}

// The release layout. scripts/assets.txt is the one written copy: build.sh reads it, get.sh
// carries a checked copy, get.ps1 names the Windows pair, and a test fails when these differ.
const (
	assetPrefix = "ahto"
	// ArchiveExt ends every Unix archive name.
	ArchiveExt = ".tar.gz"
	// ArchiveEntry is the file inside a Unix archive, in a folder named like the archive.
	ArchiveEntry = "ahto"
	// WindowsArchiveExt and WindowsArchiveEntry are the same for the Windows .zip.
	WindowsArchiveExt   = ".zip"
	WindowsArchiveEntry = "ahto.exe"
)

// binaryName is the file an archive holds: ahto, or ahto.exe in a .zip.
func binaryName(archive string) string {
	if strings.HasSuffix(archive, WindowsArchiveExt) {
		return WindowsArchiveEntry
	}
	return ArchiveEntry
}

// Entry is the path of the binary inside the named archive: ahto-linux-amd64/ahto.
func Entry(asset string) string {
	return strings.TrimSuffix(strings.TrimSuffix(asset, ArchiveExt), WindowsArchiveExt) + "/" + binaryName(asset)
}

// Release is one published release.
type Release struct {
	Tag    string
	Time   time.Time
	Assets []string
}

// Has says whether the release carries the named file.
func (r Release) Has(name string) bool {
	for _, a := range r.Assets {
		if a == name {
			return true
		}
	}
	return false
}

// Client asks GitHub and downloads. The zero value uses API and a 15 minute HTTP client.
type Client struct {
	HTTP *http.Client
	API  string
	// Report, when set, is told each step of Install as it starts: phase is download,
	// verify, unpack, check or replace. During download it is called again as bytes arrive,
	// with done and total in bytes (total 0 when the server sent no length). A nil Report
	// costs nothing: the download is a plain copy.
	Report func(phase string, done, total int64)
}

// report calls Report for a step without a count.
func (c Client) report(phase string) {
	if c.Report != nil {
		c.Report(phase, 0, 0)
	}
}

// meter is the writer of a download with a Report: it counts what passes and reports at
// most every reportEvery, and once more at the end.
type meter struct {
	w      io.Writer
	report func(done, total int64)
	total  int64
	done   int64
	last   time.Time
}

const reportEvery = 50 * time.Millisecond

func (m *meter) Write(p []byte) (int, error) {
	n, err := m.w.Write(p)
	m.done += int64(n)
	if now := time.Now(); now.Sub(m.last) >= reportEvery {
		m.last = now
		m.report(m.done, m.total)
	}
	return n, err
}

func (m *meter) setTotal(n int64) { m.total = n }

func (c Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 15 * time.Minute}
}

// Latest is the newest release; GitHub leaves drafts and prereleases out of it.
func (c Client) Latest(ctx context.Context) (Release, error) {
	api := c.API
	if api == "" {
		api = API
	}
	var v struct {
		Tag       string    `json:"tag_name"`
		Published time.Time `json:"published_at"`
		Assets    []struct {
			Name string `json:"name"`
		} `json:"assets"`
	}
	if _, err := forge.GetJSON(ctx, c.http(), api+"/releases/latest", "", &v); err != nil {
		if errors.Is(err, forge.ErrNotFound) {
			return Release{}, errors.New("GitHub shows no ahto release to anyone signed out")
		}
		return Release{}, err
	}
	if !IsStable(v.Tag) {
		return Release{}, fmt.Errorf("GitHub's newest release is %q, not a version such as v0.1.2", v.Tag)
	}
	r := Release{Tag: v.Tag, Time: v.Published.UTC()}
	for _, a := range v.Assets {
		r.Assets = append(r.Assets, a.Name)
	}
	return r, nil
}

// Install puts the binary of the archive name from `from` (a release URL or a directory, as
// get.sh --from) in place of target:
//  1. read the release's SHA256SUMS; a release without a sum for name is refused
//  2. download name into a new file beside target, hashing it on the way
//  3. refuse it when the sum differs
//  4. unpack its ahto into a new file beside target
//  5. run it with --version; when want is set, it must say ahto version <want>
//  6. move it over target
//
// Nothing replaces target until all of that passed. It returns the version the new binary
// reports.
func (c Client) Install(ctx context.Context, from, name, target, want string) (string, error) {
	sums, err := c.read(ctx, from, "SHA256SUMS", maxSums)
	if err != nil {
		return "", err
	}
	sum, err := sumFor(sums, name)
	if err != nil {
		if strings.HasSuffix(name, ArchiveExt) {
			// Releases up to v0.1.5 have only the raw ahto-<os>-<arch>; this client reads archives.
			err = fmt.Errorf("%w (releases before the archive layout, v0.1.5 and older, have only raw binaries: install one with the scripts/get.sh of that release)", err)
		}
		return "", err
	}
	dir := filepath.Dir(target)
	arc, err := os.CreateTemp(dir, ".ahto-upgrade-*")
	if err != nil {
		return "", fmt.Errorf("cannot write in %s (%w); ahto upgrade never uses sudo: install into a directory you own with scripts/get.sh --bin-dir", dir, err)
	}
	defer func() { _ = os.Remove(arc.Name()) }()
	h := sha256.New()
	c.report("download") // the rate and the eta count from the archive, not from SHA256SUMS
	err = c.copy(ctx, from, name, io.MultiWriter(arc, h))
	if cerr := arc.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	c.report("verify")
	if got := hex.EncodeToString(h.Sum(nil)); got != sum {
		return "", fmt.Errorf("%s does not match SHA256SUMS (got %s, want %s); nothing was replaced", name, got, sum)
	}
	c.report("unpack")
	tmp, err := unpack(arc.Name(), dir, binaryName(name))
	if err != nil {
		return "", fmt.Errorf("%s: %w; nothing was replaced", name, err)
	}
	done := false
	defer func() {
		if !done {
			_ = os.Remove(tmp)
		}
	}()
	if err := os.Chmod(tmp, 0o755); err != nil { //nolint:gosec // the new ahto must be executable, as get.sh installs it
		return "", err
	}
	c.report("check")
	got, err := version(ctx, tmp)
	if err != nil {
		return "", fmt.Errorf("the downloaded %s does not run on this machine: %w; nothing was replaced", name, err)
	}
	if want != "" && got != want {
		return "", fmt.Errorf("the downloaded %s says it is %s, not %s; nothing was replaced", name, got, want)
	}
	c.report("replace")
	if err := replace(tmp, target); err != nil {
		return "", err
	}
	done = true
	return got, nil
}

// unpack writes the file named bin (ahto, or ahto.exe) of the archive, a .tar.gz or a .zip,
// to a new file in dir and returns its path. Only the entry's base name is looked at, so a
// crafted path in the archive cannot write anywhere else.
func unpack(archive, dir, bin string) (string, error) {
	if bin == "ahto.exe" {
		return unpackZip(archive, dir, bin)
	}
	in, err := os.Open(archive)
	if err != nil {
		return "", err
	}
	defer func() { _ = in.Close() }()
	zr, err := gzip.NewReader(in)
	if err != nil {
		return "", err
	}
	defer func() { _ = zr.Close() }()
	tr := tar.NewReader(zr)
	for {
		hd, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return "", fmt.Errorf("the archive has no %s file", bin)
		}
		if err != nil {
			return "", err
		}
		if hd.Typeflag != tar.TypeReg || filepath.Base(hd.Name) != bin {
			continue
		}
		return writeTemp(dir, bin, tr, hd.Name)
	}
}

// unpackZip is unpack for a .zip.
func unpackZip(archive, dir, bin string) (string, error) {
	zr, err := zip.OpenReader(archive)
	if err != nil {
		return "", err
	}
	defer func() { _ = zr.Close() }()
	for _, zf := range zr.File {
		if !zf.Mode().IsRegular() || path.Base(strings.ReplaceAll(zf.Name, `\`, "/")) != bin {
			continue
		}
		if zf.UncompressedSize64 > maxBinary {
			return "", fmt.Errorf("%s is larger than %d bytes", zf.Name, maxBinary)
		}
		rc, err := zf.Open()
		if err != nil {
			return "", err
		}
		p, err := writeTemp(dir, bin, rc, zf.Name)
		_ = rc.Close()
		return p, err
	}
	return "", fmt.Errorf("the archive has no %s file", bin)
}

// writeTemp copies r (one archive entry, at most maxBinary) to a new file in dir. The name
// of a new ahto.exe ends in .exe, so Windows runs it.
func writeTemp(dir, bin string, r io.Reader, name string) (string, error) {
	pattern := ".ahto-upgrade-*"
	if strings.HasSuffix(bin, ".exe") {
		pattern += ".exe"
	}
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	err = limited(f, r, maxBinary, name)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// OldSuffix is added to the exe's path for the copy a Windows upgrade moves aside.
const OldSuffix = ".old"

// RemoveOld deletes the .old copy of the running exe that a Windows upgrade could not delete
// while it ran (issue #625). Call it early at startup. It does one os.Remove, only on Windows,
// and a failure is logged at debug level and ignored.
func RemoveOld() {
	if runtime.GOOS != "windows" {
		return
	}
	exe, err := Executable()
	if err != nil {
		slog.Debug("upgrade: no exe path, leaving any .old file", "err", err)
		return
	}
	removeOld(exe)
}

// Executable is the path of the running exe with symlinks resolved, the file `replace` puts
// the .old copy next to. When the links cannot be resolved it is the raw path.
func Executable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return resolve(exe), nil
}

// Resolve is exe with its symlinks resolved.
func Resolve(exe string) string { return resolve(exe) }

func resolve(exe string) string { return datadir.Real(exe) }

func removeOld(exe string) {
	if err := os.Remove(exe + OldSuffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Debug("upgrade: could not remove the old exe", "err", err)
	}
}

// replace moves tmp over target. Windows will not overwrite or delete a running .exe but
// lets it be renamed, so the old file is moved aside first (and removed at once when it
// can be, else it stays as target.old until the next upgrade). A virus scanner can hold a
// file just written, so each rename is retried for a few seconds while Windows says the
// file is in use (retry.Rename).
// context.Background() is used because a cancel must not cut the swap or its rollback short.
func replace(tmp, target string) error {
	if runtime.GOOS != "windows" {
		return os.Rename(tmp, target)
	}
	old := target + OldSuffix
	_ = os.Remove(old)
	if err := retry.Rename(context.Background(), target, old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := retry.Rename(context.Background(), tmp, target); err != nil {
		_ = retry.Rename(context.Background(), old, target)
		return err
	}
	_ = os.Remove(old)
	return nil
}

// version runs bin --version and returns the version it prints ("ahto version v0.1.2").
func version(ctx context.Context, bin string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// ahto-scan: reviewed bin is the release binary the person asked ahto upgrade for, run only after its SHA256 matched SHA256SUMS; the argument is the constant --version (study 0063)
	out, err := exec.CommandContext(ctx, bin, "--version").Output()
	if err != nil {
		return "", err
	}
	f := strings.Fields(string(out))
	if len(f) != 3 || f[0] != "ahto" || f[1] != "version" {
		return "", fmt.Errorf("--version printed %q", strings.TrimSpace(string(out)))
	}
	return f[2], nil
}

// sumFor finds name in SHA256SUMS (`sha256sum` lines: "<hex>  <name>", "*" for binary mode).
func sumFor(sums []byte, name string) (string, error) {
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == name && len(f[0]) == 64 {
			return strings.ToLower(f[0]), nil
		}
	}
	return "", fmt.Errorf("SHA256SUMS has no sum for %s, so it is not installed", name)
}

// read returns a small file of the release.
func (c Client) read(ctx context.Context, from, name string, limit int64) ([]byte, error) {
	var b bytes.Buffer
	if err := c.fetch(ctx, from, name, &b, limit); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// copy writes a file of the release to w.
func (c Client) copy(ctx context.Context, from, name string, w io.Writer) error {
	if c.Report != nil {
		m := &meter{w: w, report: func(done, total int64) { c.Report("download", done, total) }}
		err := c.fetch(ctx, from, name, m, maxBinary)
		if err == nil {
			c.Report("download", m.done, max(m.total, m.done))
		}
		return err
	}
	return c.fetch(ctx, from, name, w, maxBinary)
}

// fetch reads from/name into w, at most limit bytes. from is an https URL (or http on
// loopback, for a local release server and tests) or a directory.
func (c Client) fetch(ctx context.Context, from, name string, w io.Writer, limit int64) error {
	from = strings.TrimSuffix(from, "/")
	u, err := url.Parse(from)
	if err != nil || u.Scheme == "" || len(u.Scheme) == 1 { // C:\ is a path, not a URL
		f, err := os.Open(filepath.Join(from, name))
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		if fi, err := f.Stat(); err == nil {
			sizeHint(w, fi.Size())
		}
		return limited(w, f, limit, name)
	}
	if !loopback.HTTPSOrLocal(u) {
		return fmt.Errorf("%s: a release is downloaded over https only", from)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, from+"/"+name, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "ahto")
	resp, err := c.http().Do(req)
	if err != nil {
		return fmt.Errorf("downloading %s: %w", name, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("downloading %s: %s", name, resp.Status)
	}
	sizeHint(w, resp.ContentLength)
	return limited(w, resp.Body, limit, name)
}

// sizeHint tells a download's meter how long the file is; a length of -1 is unknown.
func sizeHint(w io.Writer, n int64) {
	if m, ok := w.(*meter); ok && n > 0 {
		m.setTotal(n)
	}
}

func limited(w io.Writer, r io.Reader, limit int64, name string) error {
	n, err := io.Copy(w, io.LimitReader(r, limit+1))
	if err != nil {
		return fmt.Errorf("downloading %s: %w", name, err)
	}
	if n > limit {
		return fmt.Errorf("%s is larger than %d bytes", name, limit)
	}
	return nil
}

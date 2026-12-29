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
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"github.com/inorbithr/ahto/src/forge"
	"github.com/inorbithr/ahto/src/internal/childenv"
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

// IsRelease says whether version names a stable or edge release. A release candidate is not one,
// though it is signed: IsTag tells a signed release of any kind from a build from source.
func IsRelease(version string) bool { return releaseTag.MatchString(version) }

// IsStable says whether version is a stable release, vX.Y.Z, not an edge prerelease. What is
// offered as an update is stable only, until channel selection comes with RFC 0054.
func IsStable(version string) bool { return stableTag.MatchString(version) }

// Newer says whether latest is a later stable release than current. A build from source as
// current, or a prerelease as latest, makes it false; a release candidate is older than its
// stable release.
func Newer(current, latest string) bool {
	return IsTag(current) && IsStable(latest) && semver.Compare(latest, current) > 0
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
	// Trust judges a release's signed statement; Install and Verify refuse without a key.
	Trust Trust
	// Current is the running version, for the downgrade rule; Channel is the requested channel
	// ("" is stable); Newest says the newest release was asked for (the age window applies);
	// AllowDowngrade lets an older signed release in.
	Current        string
	Channel        string
	Newest         bool
	AllowDowngrade bool
	// Report, when set, is told each step of Install as it starts: phase is download,
	// verify, unpack, check or replace. During download it is called again as bytes arrive,
	// with done and total in bytes (total 0 when the server sent no length). A nil Report
	// costs nothing: the download is a plain copy.
	Report func(phase string, done, total int64)

	// versionOf stands in for version in a test that installs a real build whose version is
	// not a release tag.
	versionOf func(ctx context.Context, bin string) (string, error)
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
// get.sh --from) in place of target (RFC 0054, section 2):
//  1. read RELEASE.txt, its signature and SHA256SUMS; check the signature (prefix, key,
//     revoked list), then tag, channel and issued-at, then the hash of SHA256SUMS
//  2. refuse a release older than the running one unless AllowDowngrade is set
//  3. download name beside target, hashing it on the way, and refuse it when its sum differs
//  4. unpack its ahto into a new file beside target and hash it against the statement's
//     binary-sha256 for this platform, before anything runs it
//  5. run it with --version; it must say ahto version <the release's tag>
//  6. hash it again just before the move, keep the old binary as target.previous with the
//     statement it was installed under, and move the new one over target
//
// Nothing replaces target until all of that passed. want, when set, is the release asked
// for.
func (c Client) Install(ctx context.Context, from, name, target, want string) (Installed, error) {
	rel, err := c.statement(ctx, from, want)
	if err != nil {
		return Installed{}, err
	}
	s := rel.Statement
	if want == "" {
		want = s.Tag
	}
	if cur := c.Current; IsTag(cur) && semver.Compare(s.Tag, cur) < 0 && !c.AllowDowngrade {
		return Installed{}, fmt.Errorf("%s is older than the running %s: an upgrade never goes back; to install it on purpose run `ahto upgrade --version %s --allow-downgrade`", s.Tag, cur, s.Tag)
	}
	wantBin, ok := s.Binaries[PlatformKey(name)]
	if !ok {
		return Installed{}, fmt.Errorf("the signed statement of %s has no binary for %s", s.Tag, PlatformKey(name))
	}
	sum, err := sumFor(rel.Sums, name)
	if err != nil {
		if strings.HasSuffix(name, ArchiveExt) {
			// Releases up to v0.1.5 have only the raw ahto-<os>-<arch>; this client reads archives.
			err = fmt.Errorf("%w (releases before the archive layout, v0.1.5 and older, have only raw binaries: install one with the scripts/get.sh of that release)", err)
		}
		return Installed{}, err
	}
	dir := filepath.Dir(target)
	arc, err := os.CreateTemp(dir, ".ahto-upgrade-*")
	if err != nil {
		return Installed{}, fmt.Errorf("cannot write in %s (%w); ahto upgrade never uses sudo: install into a directory you own with scripts/get.sh --bin-dir", dir, err)
	}
	defer func() { _ = os.Remove(arc.Name()) }()
	h := sha256.New()
	c.report("download") // the rate and the eta count from the archive, not from SHA256SUMS
	err = c.copy(ctx, from, name, io.MultiWriter(arc, h))
	if cerr := arc.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return Installed{}, err
	}
	c.report("verify")
	if got := hex.EncodeToString(h.Sum(nil)); got != sum {
		return Installed{}, fmt.Errorf("%s does not match SHA256SUMS (got %s, want %s); nothing was replaced", name, got, sum)
	}
	c.report("unpack")
	tmp, err := unpack(arc.Name(), dir, binaryName(name))
	if err != nil {
		return Installed{}, fmt.Errorf("%s: %w; nothing was replaced", name, err)
	}
	done := false
	defer func() {
		if !done {
			_ = os.Remove(tmp)
		}
	}()
	if err := os.Chmod(tmp, 0o755); err != nil { //nolint:gosec // the new ahto must be executable, as get.sh installs it
		return Installed{}, err
	}
	c.report("check") // the binary's hash against the statement, then --version
	if err := sameHash(tmp, wantBin, "the unpacked binary"); err != nil {
		return Installed{}, err
	}
	versionOf := version
	if c.versionOf != nil {
		versionOf = c.versionOf
	}
	got, err := versionOf(ctx, tmp)
	if err != nil {
		return Installed{}, fmt.Errorf("the downloaded %s does not run on this machine: %w; nothing was replaced", name, err)
	}
	if got != want {
		return Installed{}, fmt.Errorf("the downloaded %s says it is %s, not %s; nothing was replaced", name, got, want)
	}
	// Keeping the old binary may copy a whole file, so it comes first; the last hash and the
	// rename then follow at once, with nothing slow between them.
	kept, err := keepPrevious(target)
	if err != nil {
		return Installed{}, fmt.Errorf("could not keep the old binary as %s: %w; nothing was replaced", target+PreviousSuffix, err)
	}
	if err := sameHash(tmp, wantBin, "the unpacked binary just before it replaces the old one"); err != nil {
		kept.undo()
		return Installed{}, err
	}
	c.report("replace")
	if err := replace(tmp, target); err != nil {
		kept.undo()
		return Installed{}, err
	}
	done = true
	kept.commit()
	// The new binary is in place and was fully checked; a failure to record its statement
	// only costs the next --rollback its proof, and is said.
	in := Installed{Version: got, SHA256: wantBin}
	if err := writeStatement(target, rel.Raw, rel.Sig); err != nil {
		return in, &NotRecordedError{Err: err}
	}
	return in, nil
}

// Installed is the binary Install or Rollback put in place.
type Installed struct {
	Version string
	// SHA256 is its sum in hex, from the signed statement it was checked against.
	SHA256 string
}

// NotRecordedError is returned beside the installed version when the new binary is in place
// but its signed statement could not be written next to it, so --rollback cannot prove the
// next step back until another upgrade.
type NotRecordedError struct{ Err error }

func (e *NotRecordedError) Error() string {
	return "the new ahto is installed, but its signed statement could not be kept beside it (" + e.Err.Error() + "), so the next --rollback will refuse it"
}
func (e *NotRecordedError) Unwrap() error { return e.Err }

func sameHash(path, want, what string) error {
	got, err := hashFile(path)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("%s does not match the signed statement (got %s, want %s); nothing was replaced", what, got, want)
	}
	return nil
}

// verified is a release's files after Trust.Check passed.
type verified struct {
	Statement Statement
	Raw, Sig  []byte
	Sums      []byte
	Signer    string
}

// statement reads RELEASE.txt, its signature and SHA256SUMS of a release and checks them.
func (c Client) statement(ctx context.Context, from, want string) (verified, error) {
	raw, err := c.read(ctx, from, StatementFile, maxStatement)
	if err != nil {
		if errors.Is(err, errMissing) {
			return verified{}, fmt.Errorf("%w: %s is not published for it (releases up to v0.2.4 are not signed, and a release that is not signed is not installed; note that scripts/get.sh checks only the checksum, not a signature, until RFC 0054 PR 6: use a package manager or `gh attestation verify`, or wait for the first signed release)", ErrNoStatement, StatementFile)
		}
		return verified{}, err
	}
	sig, err := c.read(ctx, from, SignatureFile, maxStatement)
	if err != nil {
		return verified{}, err
	}
	sums, err := c.read(ctx, from, SumsFile, maxSums)
	if err != nil {
		return verified{}, err
	}
	c.report("verify") // the signature, the statement and the hash of SHA256SUMS
	s, id, err := c.Trust.Check(raw, sig, sums, Want{Tag: want, Channel: c.Channel, Newest: c.Newest, AllowDowngrade: c.AllowDowngrade})
	if err != nil {
		return verified{}, err
	}
	return verified{Statement: s, Raw: raw, Sig: sig, Sums: sums, Signer: id}, nil
}

// Verify checks the files of a release without installing anything (`ahto upgrade
// --verify-only`): the statement, then each archive in names against SHA256SUMS and against
// the statement's binary hash. With no names, the archives of a directory that are present.
func (c Client) Verify(ctx context.Context, from, want string, names []string) (Statement, error) {
	rel, err := c.statement(ctx, from, want)
	if err != nil {
		return Statement{}, err
	}
	if len(names) == 0 {
		for p := range rel.Statement.Binaries {
			for _, ext := range []string{ArchiveExt, WindowsArchiveExt} {
				n := assetPrefix + "-" + p + ext
				if _, err := sumFor(rel.Sums, n); err == nil && !isURL(from) {
					if _, err := os.Stat(filepath.Join(from, n)); err == nil {
						names = append(names, n)
					}
				}
			}
		}
		slices.Sort(names)
	}
	dir, err := os.MkdirTemp("", "ahto-verify-*")
	if err != nil {
		return Statement{}, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	for _, name := range names {
		sum, err := sumFor(rel.Sums, name)
		if err != nil {
			return Statement{}, err
		}
		wantBin, ok := rel.Statement.Binaries[PlatformKey(name)]
		if !ok {
			return Statement{}, fmt.Errorf("the signed statement has no binary for %s", PlatformKey(name))
		}
		f, err := os.CreateTemp(dir, "arc-*")
		if err != nil {
			return Statement{}, err
		}
		err = c.copy(ctx, from, name, f)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return Statement{}, err
		}
		got, err := binarySum(f.Name(), sum, name)
		if err != nil {
			return Statement{}, err
		}
		if got != wantBin {
			return Statement{}, fmt.Errorf("the binary in %s does not match the signed statement", name)
		}
		c.report("check")
	}
	return rel.Statement, nil
}

// PreviousSuffix names the copy of the binary an upgrade replaced; ReleaseSuffix and
// SigSuffix name the statement and signature a binary was installed under.
const (
	PreviousSuffix = ".previous"
	ReleaseSuffix  = ".release"
	SigSuffix      = ".release.sig"
)

// kept is the undo of keepPrevious: the files it set aside, for the case that the move fails.
type kept struct {
	target, prev string
	aside        []string // suffixes of the old previous files set aside under ".old"
	moved        []string // statement suffixes moved from target to previous
}

// keepPrevious makes target.previous the current target (a hard link, or a copy where the
// file system has none) and moves the statement files the current binary was installed under
// beside it. One generation is kept; the one it replaces is set aside until commit, so undo
// can put everything back if the move over target fails. A target that does not exist keeps
// nothing.
func keepPrevious(target string) (*kept, error) {
	k := &kept{target: target, prev: target + PreviousSuffix}
	if _, err := os.Lstat(target); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return k, nil
		}
		return nil, err
	}
	for _, sfx := range []string{"", ReleaseSuffix, SigSuffix} {
		if err := os.Rename(k.prev+sfx, k.prev+sfx+".old"); err == nil {
			k.aside = append(k.aside, sfx)
		} else if !errors.Is(err, fs.ErrNotExist) {
			k.undo()
			return nil, err
		}
	}
	if err := os.Link(target, k.prev); err != nil {
		if err := copyFile(target, k.prev); err != nil {
			k.undo()
			return nil, err
		}
	}
	for _, sfx := range []string{ReleaseSuffix, SigSuffix} {
		if err := os.Rename(target+sfx, k.prev+sfx); err == nil {
			k.moved = append(k.moved, sfx)
		} else if !errors.Is(err, fs.ErrNotExist) {
			k.undo()
			return nil, err
		}
	}
	return k, nil
}

// commit drops what the new previous replaced.
func (k *kept) commit() {
	for _, sfx := range k.aside {
		_ = os.Remove(k.prev + sfx + ".old")
	}
}

// undo puts target's statement files and the old previous back as they were.
func (k *kept) undo() {
	for _, sfx := range k.moved {
		_ = os.Rename(k.prev+sfx, k.target+sfx)
	}
	for _, sfx := range []string{"", ReleaseSuffix, SigSuffix} {
		_ = os.Remove(k.prev + sfx)
	}
	for _, sfx := range k.aside {
		_ = os.Rename(k.prev+sfx+".old", k.prev+sfx)
	}
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755) //nolint:gosec // the kept copy of an executable
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// writeStatement records the statement a binary was installed under, beside it.
func writeStatement(target string, raw, sig []byte) error {
	if err := os.WriteFile(target+ReleaseSuffix, raw, 0o644); err != nil { //nolint:gosec // public statement
		return err
	}
	return os.WriteFile(target+SigSuffix, sig, 0o644) //nolint:gosec // public signature
}

// Rollback puts target.previous back as target, once it checks out: the kept statement's
// signature (and the revoked list), then the hash of the kept binary against its
// binary-sha256. It does not trust the name target.previous. A rollback is an explicit
// downgrade, so the downgrade rule does not apply, the signature does. Its version is
// the tag the restored binary was installed as.
func (t Trust) Rollback(target, goos, goarch string) (Installed, error) {
	prev := target + PreviousSuffix
	fi, err := os.Lstat(prev)
	if err != nil {
		return Installed{}, fmt.Errorf("there is no %s to go back to", prev)
	}
	if !fi.Mode().IsRegular() {
		return Installed{}, fmt.Errorf("%s is not a regular file (a link or a directory was put there); it is not restored", prev)
	}
	raw, err1 := os.ReadFile(prev + ReleaseSuffix)
	sig, err2 := os.ReadFile(prev + SigSuffix)
	if err1 != nil || err2 != nil {
		return Installed{}, fmt.Errorf("%s has no kept signed statement (it was installed before releases were signed): reinstall with `ahto upgrade --version vX.Y.Z --allow-downgrade`", prev)
	}
	if _, err := t.Signer(raw, sig); err != nil {
		return Installed{}, fmt.Errorf("the kept statement of %s is refused: %w", prev, err)
	}
	s, err := ParseStatement(raw)
	if err != nil {
		return Installed{}, fmt.Errorf("the kept statement of %s: %w", prev, err)
	}
	want, ok := s.Binaries[goos+"-"+goarch]
	if !ok {
		return Installed{}, fmt.Errorf("the kept statement has no binary for %s-%s", goos, goarch)
	}
	if err := sameHash(prev, want, prev); err != nil {
		return Installed{}, fmt.Errorf("%w (the file was changed after it was kept)", err)
	}
	if err := replace(prev, target); err != nil {
		return Installed{}, err
	}
	// The restored binary now owns the statement it was installed under; nothing is kept behind it.
	_ = os.Rename(prev+ReleaseSuffix, target+ReleaseSuffix)
	_ = os.Rename(prev+SigSuffix, target+SigSuffix)
	return Installed{Version: s.Tag, SHA256: want}, nil
}

// unpack writes the file named bin (ahto, or ahto.exe) of the archive, a .tar.gz or a .zip,
// to a new file in dir and returns its path. Only the entry's base name is looked at, so a
// crafted path in the archive cannot write anywhere else.
func unpack(archive, dir, bin string) (string, error) {
	if bin == "ahto.exe" {
		return unpackZip(archive, dir, bin)
	}
	in, err := os.Open(archive) //nolint:gosec // the archive this upgrade just downloaded, or a release directory file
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
		_ = os.Remove(f.Name()) //nolint:gosec // the temp file made just above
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
	// ahto-scan: reviewed bin is the release binary the person asked ahto upgrade for, run only after its SHA256 matched the signed statement (RFC 0054); the argument is the constant --version (study 0063)
	cmd := exec.CommandContext(ctx, bin, "--version")
	cmd.Env = childenv.Strip(os.Environ())
	out, err := cmd.Output()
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
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s: %w", name, errMissing)
		}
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
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("downloading %s: %s: %w", name, resp.Status, errMissing)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("downloading %s: %s", name, resp.Status)
	}
	sizeHint(w, resp.ContentLength)
	return limited(w, resp.Body, limit, name)
}

// errMissing marks a file the release does not have (HTTP 404, or no such file in a directory).
var errMissing = errors.New("not found")

// isURL says whether from is a release URL, not a directory (C:\ is a path).
func isURL(from string) bool {
	u, err := url.Parse(strings.TrimSuffix(from, "/"))
	return err == nil && u.Scheme != "" && len(u.Scheme) > 1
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

// Package upgrade finds ahto's newest release and puts it in place of a binary, the same
// steps scripts/get.sh takes: one binary per target named ahto-<os>-<arch>, checked
// against the release's SHA256SUMS and its build provenance attestation before it is used,
// and moved over the old file so an ahto that is running keeps its file. `ahto upgrade` and the base service's CheckUpdate
// use it.
package upgrade

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"github.com/inorbithr/ahto/src/forge"
	"github.com/inorbithr/ahto/src/internal/loopback"
)

// Where the releases are: .github/workflows/release.yml publishes one for each tag v*.
const (
	API       = "https://api.github.com/repos/inorbithr/ahto"
	Downloads = "https://github.com/inorbithr/ahto/releases/download"
)

// Repo and Workflow sign a release: .github/workflows/release.yml attests every binary's
// build provenance, and Install checks a binary against it with `gh attestation verify`.
const (
	Repo     = "inorbithr/ahto"
	Workflow = Repo + "/.github/workflows/release.yml"
)

// How Install checks build provenance (Client.Attestation, --attestation).
const (
	// AttestAuto checks a binary from Downloads when gh is installed and signed in, and
	// says so when it is not; a check that fails refuses the binary.
	AttestAuto = "auto"
	// AttestRequire checks every binary, from Downloads or --from, and refuses it when gh
	// cannot check.
	AttestRequire = "require"
	// AttestSkip checks only SHA256SUMS.
	AttestSkip = "skip"
)

// Limits: SHA256SUMS is a few lines, a binary is well under the cap.
const (
	maxSums   = 1 << 20
	maxBinary = 1 << 30
)

// releaseTag is a release version, such as v0.1.2. `git describe` versions of source
// builds (v0.1.2-3-gb937550, -dirty) are valid semver too, so semver alone cannot tell.
var releaseTag = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

// IsRelease says whether version names a release, not a build from source.
func IsRelease(version string) bool { return releaseTag.MatchString(version) }

// Newer says whether latest is a later release than current. Either one not being a
// release makes it false.
func Newer(current, latest string) bool {
	return IsRelease(current) && IsRelease(latest) && semver.Compare(latest, current) > 0
}

// Asset is the release file for a target, in Go's names: ahto-darwin-arm64.
func Asset(goos, goarch string) string { return "ahto-" + goos + "-" + goarch }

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

// Client asks GitHub and downloads. The zero value uses API, a 15 minute HTTP client, and
// AttestAuto with gh from PATH.
type Client struct {
	HTTP        *http.Client
	API         string
	Attestation string // AttestAuto when empty
	GH          string // the GitHub CLI, "gh" from PATH when empty
}

// Installed is what Install put in place.
type Installed struct {
	Version    string // what the new binary says it is
	Provenance string // "checked", or why the build provenance was not checked
}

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
	if !IsRelease(v.Tag) {
		return Release{}, fmt.Errorf("GitHub's newest release is %q, not a version such as v0.1.2", v.Tag)
	}
	r := Release{Tag: v.Tag, Time: v.Published.UTC()}
	for _, a := range v.Assets {
		r.Assets = append(r.Assets, a.Name)
	}
	return r, nil
}

// Install puts the file name from `from` (a release URL or a directory, as get.sh --from)
// in place of target:
//  1. read the release's SHA256SUMS; a release without a sum for name is refused
//  2. download name into a new file beside target, hashing it on the way
//  3. refuse it when the sum differs
//  4. check its build provenance (Attestation): a sum beside the binary only proves the
//     download whole, the attestation that release.yml in Repo built it
//  5. run it with --version; when want is set, it must say ahto version <want>
//  6. move it over target
//
// Nothing replaces target until all of that passed.
func (c Client) Install(ctx context.Context, from, name, target, want string) (Installed, error) {
	var in Installed
	mode := c.Attestation
	if mode == "" {
		mode = AttestAuto
	}
	if mode != AttestAuto && mode != AttestRequire && mode != AttestSkip {
		return in, fmt.Errorf("attestation %q is not auto, require or skip", mode)
	}
	sums, err := c.read(ctx, from, "SHA256SUMS", maxSums)
	if err != nil {
		return in, err
	}
	sum, err := sumFor(sums, name)
	if err != nil {
		return in, err
	}
	dir := filepath.Dir(target)
	f, err := os.CreateTemp(dir, ".ahto-upgrade-*")
	if err != nil {
		return in, fmt.Errorf("cannot write in %s (%w); ahto upgrade never uses sudo: install into a directory you own with scripts/get.sh --bin-dir", dir, err)
	}
	tmp := f.Name()
	done := false
	defer func() {
		if !done {
			_ = os.Remove(tmp)
		}
	}()
	h := sha256.New()
	err = c.copy(ctx, from, name, io.MultiWriter(f, h))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return in, err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sum {
		return in, fmt.Errorf("%s does not match SHA256SUMS (got %s, want %s); nothing was replaced", name, got, sum)
	}
	switch {
	case mode == AttestSkip:
		in.Provenance = "not checked (attestation skip)"
	case mode == AttestAuto && !strings.HasPrefix(from, Downloads+"/"):
		in.Provenance = "not checked: not a GitHub release (attestation require checks it)"
	default:
		if in.Provenance, err = c.attest(ctx, tmp, mode == AttestRequire); err != nil {
			return in, fmt.Errorf("%s: %w; nothing was replaced", name, err)
		}
	}
	if err := os.Chmod(tmp, 0o755); err != nil { //nolint:gosec // the new ahto must be executable, as get.sh installs it
		return in, err
	}
	if in.Version, err = version(ctx, tmp); err != nil {
		return in, fmt.Errorf("the downloaded %s does not run on this machine: %w; nothing was replaced", name, err)
	}
	if want != "" && in.Version != want {
		return in, fmt.Errorf("the downloaded %s says it is %s, not %s; nothing was replaced", name, in.Version, want)
	}
	if err := os.Rename(tmp, target); err != nil {
		return in, err
	}
	done = true
	return in, nil
}

// ghSignedOut is the exit code of gh for a command that needs a sign-in it does not have.
const ghSignedOut = 4

// attest checks file's build provenance with `gh attestation verify`: GitHub keeps the
// attestation by the file's digest, so a copy of a release binary checks as well. When gh
// is missing or signed out it says why it did not check, or fails when required.
func (c Client) attest(ctx context.Context, file string, required bool) (string, error) {
	gh := c.GH
	if gh == "" {
		gh = "gh"
	}
	why := ""
	path, err := exec.LookPath(gh)
	if err != nil {
		why = "the GitHub CLI (gh) is not installed"
	} else {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		out, err := exec.CommandContext(ctx, path, "attestation", "verify", file, "--repo", Repo, "--signer-workflow", Workflow).CombinedOutput() //nolint:gosec // gh, with fixed arguments and a file Install wrote
		var exit *exec.ExitError
		switch {
		case err == nil:
			return "checked", nil
		case errors.As(err, &exit) && exit.ExitCode() == ghSignedOut:
			why = "gh is not signed in (gh auth login)"
		default:
			return "", fmt.Errorf("its build provenance does not check against %s (gh attestation verify: %s)", Workflow, lastLine(out, err))
		}
	}
	if required {
		return "", fmt.Errorf("attestation require, but %s", why)
	}
	return "not checked: " + why, nil
}

// lastLine is the last line gh printed, or err when it printed nothing.
func lastLine(out []byte, err error) string {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if l := strings.TrimSpace(lines[len(lines)-1]); l != "" {
		return l
	}
	return err.Error()
}

// version runs bin --version and returns the version it prints ("ahto version v0.1.2").
func version(ctx context.Context, bin string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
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
		return limited(w, f, limit, name)
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !loopback.Host(u.Hostname())) {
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
	return limited(w, resp.Body, limit, name)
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

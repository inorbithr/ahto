package upgrade

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/internal/digest"
	"github.com/inorbithr/ahto/src/internal/sign"
)

// The release statement (RFC 0054, section 1): RELEASE.txt and its detached RELEASE.txt.sig,
// signed under DomainRelease with the key that signs crawl bundles (src/internal/sign is the
// one signer; bundles use their own domain, so neither signature verifies as the other).
const (
	StatementFile = "RELEASE.txt"
	SignatureFile = "RELEASE.txt.sig"
	SumsFile      = "SHA256SUMS"

	// DomainRelease is the prefix of the signed bytes.
	DomainRelease = "ahto/release/v1\n"

	// DefaultWindow is how old the statement of the newest release may be before it is
	// reported as stale instead of as "up to date".
	DefaultWindow = 90 * 24 * time.Hour

	// ChannelStable is the only channel PR 1 installs from; channels are RFC 0054 PR 4.
	ChannelStable = "stable"

	maxStatement = 64 << 10
)

// Statement is what the signature covers: which release a set of files belongs to.
type Statement struct {
	Tag        string
	Channel    string
	IssuedAt   time.Time
	SumsSHA256 string
	// Binaries maps a platform ("darwin-arm64") to the sha256 of the unpacked binary.
	Binaries map[string]string
}

const stampLayout = "2006-01-02T15:04:05Z"

// Marshal is the bytes that are signed: one `key: value` line each, platforms sorted.
func (s Statement) Marshal() []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "tag: %s\nchannel: %s\nissued-at: %s\nsums-sha256: %s\n", s.Tag, s.Channel, s.IssuedAt.UTC().Format(stampLayout), s.SumsSHA256)
	keys := make([]string, 0, len(s.Binaries))
	for k := range s.Binaries {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "binary-sha256 %s: %s\n", k, s.Binaries[k])
	}
	return b.Bytes()
}

var (
	tagForm  = regexp.MustCompile(`^v\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$`)
	hex64    = regexp.MustCompile(`^[0-9a-f]{64}$`)
	platform = regexp.MustCompile(`^[a-z0-9]+-[a-z0-9]+$`)
	channels = regexp.MustCompile(`^[a-z]+$`)
)

// ParseStatement reads a statement strictly: the four header lines in order, then one
// binary-sha256 line per platform, nothing else.
func ParseStatement(b []byte) (Statement, error) {
	bad := func(format string, a ...any) (Statement, error) {
		return Statement{}, fmt.Errorf("RELEASE.txt: "+format, a...)
	}
	var s Statement
	s.Binaries = map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	var head []string
	for sc.Scan() {
		line := sc.Text()
		k, v, ok := strings.Cut(line, ": ")
		if !ok || v == "" || strings.ContainsAny(v, " \r\t") {
			return bad("unreadable line %q", line)
		}
		if len(head) < 4 {
			head = append(head, k)
			switch len(head) {
			case 1:
				if k != "tag" || !IsTag(v) {
					return bad("the first line must be `tag: vX.Y.Z`")
				}
				s.Tag = v
			case 2:
				if k != "channel" || !channels.MatchString(v) {
					return bad("the second line must be `channel: <name>`")
				}
				s.Channel = v
			case 3:
				t, err := time.Parse(stampLayout, v)
				if k != "issued-at" || err != nil {
					return bad("the third line must be `issued-at: <UTC time>`")
				}
				s.IssuedAt = t
			case 4:
				if k != "sums-sha256" || !hex64.MatchString(v) {
					return bad("the fourth line must be `sums-sha256: <hex>`")
				}
				s.SumsSHA256 = v
			}
			continue
		}
		p, ok := strings.CutPrefix(k, "binary-sha256 ")
		if !ok || !platform.MatchString(p) || !hex64.MatchString(v) {
			return bad("unreadable line %q", line)
		}
		if _, dup := s.Binaries[p]; dup {
			return bad("platform %s is listed twice", p)
		}
		s.Binaries[p] = v
	}
	if len(head) < 4 {
		return bad("incomplete")
	}
	if len(s.Binaries) == 0 {
		return bad("no binary-sha256 line")
	}
	if !bytes.Equal(s.Marshal(), b) {
		return bad("not in the canonical form (order, spacing or time format)")
	}
	return s, nil
}

// PlatformKey is the statement's name for an archive: ahto-darwin-arm64.tar.gz is darwin-arm64.
func PlatformKey(asset string) string {
	a := strings.TrimSuffix(strings.TrimSuffix(asset, ArchiveExt), WindowsArchiveExt)
	return strings.TrimPrefix(a, assetPrefix+"-")
}

// ChannelOf is the channel a tag belongs to: a -edge.N prerelease is edge, any other is stable.
func ChannelOf(tag string) string {
	switch {
	case strings.Contains(tag, "-edge."):
		return "edge"
	case strings.Contains(tag, "-"):
		return "prerelease" // a -rc.N tag: signed, installed only by naming it with --version
	}
	return ChannelStable
}

// IsTag says whether s is a release tag a statement may name: vX.Y.Z or a prerelease of it.
func IsTag(s string) bool { return tagForm.MatchString(s) }

// Trust is what a binary carries to judge a release: the keys it accepts (the current one
// and, for one release, the next), the key ids it has revoked, the floor of issued-at below
// which a statement is a replay, and the clock.
type Trust struct {
	Keys    []ed25519.PublicKey
	Revoked []string
	// Floor is the time the running binary was built; a statement issued before it is older
	// than this binary. Zero means none (a build that does not know its date).
	Floor time.Time
	// Window is how old a statement may be when the newest release is wanted (0: DefaultWindow).
	Window time.Duration
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

// Want is what the caller asked for, which the statement must agree with.
type Want struct {
	// Tag is the release asked for; empty means any (the statement then names it).
	Tag string
	// Channel is the requested channel; empty is ChannelStable.
	Channel string
	// Newest says the newest release was asked for, so the age window applies.
	Newest bool
	// AllowDowngrade lifts the floor: an older signed release is wanted on purpose.
	AllowDowngrade bool
}

// ErrNoStatement is wrapped by the error for a release without RELEASE.txt.
var ErrNoStatement = errors.New("the release has no signed statement")

// Signer checks the signature of a statement: prefix, key, revoked list. It returns the id of
// the key that signed. Nothing else is looked at, so a rollback can use it alone.
func (t Trust) Signer(statement, sig []byte) (string, error) {
	if len(t.Keys) == 0 {
		return "", errors.New("this build carries no release key, so it cannot check a release (a build from source: install a release from a package manager, or verify a download with `gh attestation verify`)")
	}
	id, err := sign.SignerID(sig)
	if err != nil {
		return "", fmt.Errorf("%s is not a signature file", SignatureFile)
	}
	if slices.Contains(t.Revoked, id) {
		return id, fmt.Errorf("the release is signed by key %s, which this ahto lists as revoked: do not install it; reinstall ahto from a trusted source (CREDENTIALS.md, section: If the publisher key leaks)", id)
	}
	if err := sign.Verify(t.Keys, DomainRelease, statement, sig); err != nil {
		if errors.Is(err, sign.ErrBad) {
			return id, fmt.Errorf("the signature of %s is not from a key this ahto trusts (key %s) or does not match the file", StatementFile, id)
		}
		return id, fmt.Errorf("%s: %w", SignatureFile, err)
	}
	return id, nil
}

// Check verifies a release's statement for what was asked, before anything on disk changes:
// signature, then tag, channel and issued-at, then the hash of SHA256SUMS.
func (t Trust) Check(statement, sig, sums []byte, w Want) (Statement, string, error) {
	id, err := t.Signer(statement, sig)
	if err != nil {
		return Statement{}, id, err
	}
	s, err := ParseStatement(statement)
	if err != nil {
		return Statement{}, id, err
	}
	if w.Tag != "" && s.Tag != w.Tag {
		return Statement{}, id, fmt.Errorf("the statement is for %s, not the %s that was asked for; nothing was replaced", s.Tag, w.Tag)
	}
	ch := w.Channel
	if ch == "" {
		// A release named on purpose (--version v0.3.0-edge.1) is installed on its own channel;
		// without a name the channel is stable, so an edge file never passes for the newest stable.
		ch = ChannelStable
		if w.Tag != "" {
			ch = ChannelOf(w.Tag)
		}
	}
	if s.Channel != ch {
		return Statement{}, id, fmt.Errorf("the statement is for the %s channel, not %s; nothing was replaced", s.Channel, ch)
	}
	now := time.Now
	if t.Now != nil {
		now = t.Now
	}
	if s.IssuedAt.After(now().Add(24 * time.Hour)) {
		return Statement{}, id, fmt.Errorf("the statement is dated %s, in the future; check this machine's clock", s.IssuedAt.Format(stampLayout))
	}
	if t.Floor.IsZero() && !w.AllowDowngrade {
		return Statement{}, id, errors.New("this ahto was built without a date to compare a release with (no git history when it was made), so it cannot tell a new release from a replayed old one; refused (--allow-downgrade installs the release on purpose, or install an official build)")
	}
	if !w.AllowDowngrade && s.IssuedAt.Before(t.Floor) {
		return Statement{}, id, fmt.Errorf("the statement was issued %s, before this ahto was built (%s): an older signed release is being offered as new; refused (--allow-downgrade to install it on purpose)", s.IssuedAt.Format(stampLayout), t.Floor.Format(stampLayout))
	}
	win := t.Window
	if win == 0 {
		win = DefaultWindow
	}
	if w.Newest && now().Sub(s.IssuedAt) > win {
		return Statement{}, id, fmt.Errorf("the newest release's statement is %d days old (limit %d): the mirror looks frozen, or no release has been made for a while; not reporting it as up to date (to install this release anyway, name it: ahto upgrade --version %s)",
			int(now().Sub(s.IssuedAt).Hours()/24), int(win.Hours()/24), s.Tag)
	}
	if got, _, _ := digest.Reader(bytes.NewReader(sums)); got != s.SumsSHA256 {
		return Statement{}, id, errors.New("SHA256SUMS is not the file the statement signed (its hash differs); nothing was replaced")
	}
	return s, id, nil
}

// BuildStatement is the statement of a release directory (the release side): the hash of its
// SHA256SUMS and, for every full archive the sums list, the hash of the binary inside it
// (after checking the archive against its sum line). One statement for the whole directory.
func BuildStatement(dir, tag, channel string, issued time.Time) (Statement, error) {
	sums, err := os.ReadFile(filepath.Join(dir, SumsFile))
	if err != nil {
		return Statement{}, err
	}
	sum, _, _ := digest.Reader(bytes.NewReader(sums))
	s := Statement{Tag: tag, Channel: channel, IssuedAt: issued.UTC().Truncate(time.Second), SumsSHA256: sum, Binaries: map[string]string{}}
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) != 2 {
			continue
		}
		name := strings.TrimPrefix(f[1], "*")
		if !strings.HasPrefix(name, assetPrefix+"-") || (!strings.HasSuffix(name, ArchiveExt) && !strings.HasSuffix(name, WindowsArchiveExt)) {
			continue
		}
		bin, err := binarySum(filepath.Join(dir, name), f[0], name)
		if err != nil {
			return Statement{}, err
		}
		s.Binaries[PlatformKey(name)] = bin
	}
	if len(s.Binaries) == 0 {
		return Statement{}, errors.New("SHA256SUMS lists no ahto archive")
	}
	return s, nil
}

// binarySum checks an archive file against its expected sum and returns the sha256 of the
// binary inside it.
func binarySum(archive, wantSum, name string) (string, error) {
	got, err := hashFile(archive)
	if err != nil {
		return "", err
	}
	if got != wantSum {
		return "", fmt.Errorf("%s does not match its line of SHA256SUMS", name)
	}
	tmp, err := unpack(archive, filepath.Dir(archive), binaryName(name))
	if err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	defer func() { _ = os.Remove(tmp) }() //nolint:gosec // tmp is the file unpack just made in the release directory
	return hashFile(tmp)
}

// hashFile is the sha256 of a file, hex (the one routine for hashing a file).
func hashFile(path string) (string, error) {
	f, err := os.Open(path) //nolint:gosec // a file of the release directory or the temp file of this upgrade
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h, _, err := digest.Reader(f)
	return h, err
}

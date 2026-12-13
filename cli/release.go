package cli

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/bundle"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/upgrade"
)

// Compiled into a release build (scripts/build.sh). publisherKey (cli/bundle.go) holds the
// public key, or two separated by commas while one is being replaced (RFC 0054: the current
// and, for one release, the next). revokedKeys lists the key ids this build refuses, comma
// separated: a release signed by one of them is never installed (CREDENTIALS.md, section: If the publisher key leaks).
// buildFloor is the commit time of the build, UTC RFC 3339: a statement issued before it is
// older than this binary.
var (
	revokedKeys string
	buildFloor  string
)

// compiledKeys is the public keys compiled into this build, as written.
func compiledKeys() []string { return keyList(publisherKey) }

func keyList(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' })
}

// compiledRevoked is the revoked key ids compiled into this build, read by the one parser
// (src/internal/sign). A release statement and a crawl bundle both refuse these keys.
func compiledRevoked() ([]string, error) { return bundle.ParseRevoked(revokedKeys) }

// releaseTrust is what this build trusts to judge a release. A key that does not parse is
// left out, and with none the upgrade refuses and says it carries no key. A revoked list that
// does not parse is an error, never a list with an entry missing. A build with no floor (no
// git history when it was made) keeps a zero Floor, which the check refuses.
func releaseTrust() (upgrade.Trust, error) {
	var t upgrade.Trust
	for _, k := range compiledKeys() {
		if pub, err := p2p.ParseCA(k); err == nil {
			t.Keys = append(t.Keys, pub)
		}
	}
	var err error
	if t.Revoked, err = compiledRevoked(); err != nil {
		return t, fmt.Errorf("this build's revoked list is unreadable: %w", err)
	}
	if f, err := time.Parse(time.RFC3339, buildFloor); err == nil {
		t.Floor = f
	}
	return t, nil
}

// ReleaseCommand is `ahto release`: the release side of RFC 0054, run by release.yml in the
// `release` environment.
func ReleaseCommand() *ucli.Command {
	return &ucli.Command{
		Name:     "release",
		Usage:    "sign a release directory (the release workflow's step)",
		Category: "Look after ahto",
		Commands: []*ucli.Command{{
			Name:  "sign",
			Usage: "write RELEASE.txt and RELEASE.txt.sig for a release directory",
			Description: "Reads <dir>/SHA256SUMS and the archives it lists, writes the signed statement\n" +
				"(tag, channel, issued-at, hash of SHA256SUMS, hash of each unpacked binary) and signs it\n" +
				"under ahto/release/v1 with the key file named by " + envPublishKeyFile + ", the same key\n" +
				"that signs crawl bundles. The key is only read.",
			Flags: []ucli.Flag{
				&ucli.StringFlag{Name: "dir", Required: true, Usage: "the release directory (dist)"},
				&ucli.StringFlag{Name: "tag", Required: true, Usage: "the release tag, such as v0.3.0"},
			},
			Action: releaseSign,
		}},
	}
}

func releaseSign(_ context.Context, cmd *ucli.Command) error {
	path := os.Getenv(envPublishKeyFile)
	if path == "" {
		return fmt.Errorf("set %s to the key file path", envPublishKeyFile)
	}
	priv, _, err := p2p.LoadEd25519(path, false)
	if err != nil {
		return err
	}
	dir, tag := cmd.String("dir"), cmd.String("tag")
	if !upgrade.IsTag(tag) {
		return fmt.Errorf("--tag %s is not a release tag", tag)
	}
	s, err := upgrade.BuildStatement(dir, tag, upgrade.ChannelOf(tag), time.Now())
	if err != nil {
		return err
	}
	body := s.Marshal()
	sig, err := bundle.Sign(priv, upgrade.DomainRelease, body)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, upgrade.StatementFile), body, 0o644); err != nil { //nolint:gosec // public file
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, upgrade.SignatureFile), sig, 0o644); err != nil { //nolint:gosec // public file
		return err
	}
	id := bundle.KeyID(priv.Public().(ed25519.PublicKey))
	_, err = fmt.Fprintf(cmd.Root().Writer, "signed %s (%s channel, %d platforms) with key %s\n", tag, s.Channel, len(s.Binaries), id)
	return err
}

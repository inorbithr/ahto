package cli

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/bundle"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/lakedir"
	"github.com/inorbithr/ahto/src/objstore"
	"github.com/inorbithr/ahto/src/p2p"
)

// Environment names for `ahto bundle publish`. They are read with os.Getenv, not flags, so
// the secret values never show in help, in a process list or in a flag dump.
const (
	envPublishEndpoint  = EnvPrefix + "PUBLISH_S3_ENDPOINT"
	envPublishBucket    = EnvPrefix + "PUBLISH_S3_BUCKET"
	envPublishAccessKey = EnvPrefix + "PUBLISH_S3_ACCESS_KEY_ID"
	envPublishSecretKey = EnvPrefix + "PUBLISH_S3_SECRET_ACCESS_KEY"
	envPublishRegion    = EnvPrefix + "PUBLISH_S3_REGION"
	envPublishKeyFile   = EnvPrefix + "PUBLISH_KEY_FILE"
	// envBundleKeys lists the publisher public keys `ahto bundle fetch` trusts, as
	// ed25519:<base64>, separated by commas or spaces.
	envBundleKeys = EnvPrefix + "BUNDLE_TRUSTED_KEYS"
)

// DefaultBundleURL is where the project publishes bundles (atlas/rfc/0044).
const DefaultBundleURL = "https://lake.ahto.dev"

// trustedBundleKeys are the publisher keys compiled into this build, as ed25519:<base64>.
// None is set until the publisher key exists (atlas/rfc/0044, open question 2); until then
// a reader names the key with --key or AHTO_BUNDLE_TRUSTED_KEYS.
var trustedBundleKeys []string

// BundleCommand is `ahto bundle`: publish a crawl as a signed, downloadable bundle
// (atlas/rfc/0044, Part B).
func BundleCommand() *ucli.Command {
	return &ucli.Command{
		Name:     "bundle",
		Usage:    "publish a crawled lake as a signed bundle, or download one",
		Category: "Tools",
		Commands: []*ucli.Command{
			{
				Name:  "publish",
				Usage: "upload the lake's files as content-addressed objects, then the signed manifest",
				Description: "Objects go first, then manifest.json and manifest.sig, then latest.json last, so a reader " +
					"never sees a bundle with a missing file. Objects already in the bucket are skipped, so a stopped run " +
					"is resumed by running it again. Settings come from the environment, never from flags:\n\n" +
					"  " + envPublishEndpoint + "   https://<account>.r2.cloudflarestorage.com\n" +
					"  " + envPublishBucket + "     bucket name\n" +
					"  " + envPublishAccessKey + "  access key id\n" +
					"  " + envPublishSecretKey + "  secret access key\n" +
					"  " + envPublishRegion + "     default auto\n" +
					"  " + envPublishKeyFile + "    signing key file (see `ahto bundle key`)\n\n" +
					"--dry-run needs none of them.",
				Flags: []ucli.Flag{
					&ucli.StringFlag{Name: "prefix", Value: "crawls", Usage: "key prefix in the bucket"},
					&ucli.StringFlag{Name: "id", Usage: "bundle id, one path segment (default: UTC time of the publish)"},
					&ucli.StringFlag{Name: "name", Required: true, Usage: "what was crawled, for readers (e.g. kubernetes)"},
					&ucli.StringFlag{Name: "source", Usage: "where it came from (a public URL)"},
					&ucli.StringFlag{Name: "source-commit", Usage: "the commit that was crawled"},
					&ucli.StringFlag{Name: "ahto-version", Usage: "version that crawled it (default: this one)"},
					&ucli.IntFlag{Name: "jobs", Value: 4, Usage: "objects uploaded at once"},
					&ucli.BoolFlag{Name: "dry-run", Usage: "print what would be uploaded and send nothing"},
				},
				Action: bundlePublish,
			},
			{
				Name:  "fetch",
				Usage: "download a signed bundle into a lake directory of its own",
				Description: "Reads <url>/<prefix>/latest.json, checks its signature against the trusted key, checks the " +
					"manifest against the hash latest.json carries and against its own signature, downloads every file " +
					"into a staging folder beside --dir with a sha256 check per file, runs the lake check on it, and only " +
					"then renames it to --dir. A failure at any step removes the staging folder and leaves --dir as it " +
					"was. Trusted keys: --key (repeat), " + envBundleKeys + ", or the keys compiled into the build.",
				Flags: []ucli.Flag{
					&ucli.StringFlag{Name: "url", Value: DefaultBundleURL, Usage: "public base URL of the bucket (http only for 127.0.0.1)"},
					&ucli.StringFlag{Name: "prefix", Value: "ahto", Usage: "which bundle: ahto, or languages/go"},
					&ucli.StringFlag{Name: "dir", Usage: "lake directory to install (default: <data>/bundles/<prefix>)"},
					&ucli.StringSliceFlag{Name: "key", Usage: "trusted publisher public key, ed25519:<base64> (repeat for more)"},
					&ucli.IntFlag{Name: "jobs", Value: 4, Usage: "files downloaded at once"},
				},
				Action: bundleFetch,
			},
			{
				Name:        "key",
				Usage:       "make the publisher key if missing and print its public half",
				Description: "The file is read from " + envPublishKeyFile + ". Readers trust the printed public key.",
				Action:      bundleKey,
			},
		},
	}
}

func bundleKey(_ context.Context, cmd *ucli.Command) error {
	path := os.Getenv(envPublishKeyFile)
	if path == "" {
		return fmt.Errorf("set %s to the key file path", envPublishKeyFile)
	}
	k, _, err := p2p.LoadKey(path, true)
	if err != nil {
		return err
	}
	priv, err := p2p.Ed25519(k)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(cmd.Root().Writer, p2p.FormatCA(priv.Public().(ed25519.PublicKey)))
	return err
}

func bundlePublish(ctx context.Context, cmd *ucli.Command) error {
	out := cmd.Root().Writer
	if out == nil {
		out = os.Stdout
	}
	l, err := openLake(ctx, lake.Read)
	if err != nil {
		return err
	}
	defer func() { _ = l.Close() }()
	version := cmd.String("ahto-version")
	if version == "" {
		version = cmd.Root().Version
	}
	m, err := bundle.Build(l.Dir(), l.Current(), bundle.Meta{
		Name: cmd.String("name"), Source: cmd.String("source"), SourceCommit: cmd.String("source-commit"),
		AhtoVersion: version, CrawledAt: time.Now().UTC(),
	})
	if err != nil {
		return err
	}
	id := cmd.String("id")
	if id == "" {
		id = time.Now().UTC().Format("20060102T150405Z")
	}
	prefix, err := bundle.Prefix(cmd.String("prefix"))
	if err != nil {
		return err
	}
	if cmd.Bool("dry-run") {
		bundle.Describe(out, m, prefix, id)
		return nil
	}
	var missing []string
	for _, n := range []string{envPublishEndpoint, envPublishBucket, envPublishAccessKey, envPublishSecretKey, envPublishKeyFile} {
		if os.Getenv(n) == "" {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		return errors.New("set " + strings.Join(missing, ", ") + " (names only; see ahto bundle publish --help)")
	}
	k, _, err := p2p.LoadKey(os.Getenv(envPublishKeyFile), false)
	if err != nil {
		return err
	}
	priv, err := p2p.Ed25519(k)
	if err != nil {
		return err
	}
	region := os.Getenv(envPublishRegion)
	if region == "" {
		region = "auto"
	}
	p := &bundle.Publisher{
		Client: &objstore.Client{
			Endpoint: os.Getenv(envPublishEndpoint), Bucket: os.Getenv(envPublishBucket), Region: region,
			Creds: objstore.Credentials{AccessKeyID: os.Getenv(envPublishAccessKey), SecretAccessKey: os.Getenv(envPublishSecretKey)},
		},
		Key: priv, Dir: l.Dir(), Prefix: prefix, ID: id, Jobs: cmd.Int("jobs"), Out: out,
	}
	_, err = p.Publish(ctx, m)
	return err
}

// bundleKeys is every key `bundle fetch` trusts: the flag, the environment, then the build's.
func bundleKeys(flag []string) ([]ed25519.PublicKey, error) {
	all := append([]string(nil), flag...)
	all = append(all, strings.FieldsFunc(os.Getenv(envBundleKeys), func(r rune) bool { return r == ',' || r == ' ' || r == '\n' })...)
	all = append(all, trustedBundleKeys...)
	var keys []ed25519.PublicKey
	for _, k := range all {
		pub, err := p2p.ParseCA(k)
		if err != nil {
			return nil, err
		}
		keys = append(keys, pub)
	}
	if len(keys) == 0 {
		return nil, errors.New("no trusted publisher key: pass --key ed25519:<base64> (repeat for more) or set " + envBundleKeys)
	}
	return keys, nil
}

func bundleFetch(ctx context.Context, cmd *ucli.Command) error {
	out := cmd.Root().Writer
	if out == nil {
		out = os.Stdout
	}
	keys, err := bundleKeys(cmd.StringSlice("key"))
	if err != nil {
		return err
	}
	prefix, err := bundle.Prefix(cmd.String("prefix"))
	if err != nil {
		return err
	}
	dir := cmd.String("dir")
	if dir == "" {
		if dir = lakedir.Bundles(prefix); dir == "" {
			return errors.New("neither XDG_DATA_HOME nor HOME is set; name the directory with --dir")
		}
	}
	f := &bundle.Fetcher{Base: cmd.String("url"), Prefix: prefix, Trusted: keys, Dest: dir, Jobs: cmd.Int("jobs"), Out: out}
	res, err := f.Fetch(ctx)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "installed %s (%d files, %d bytes) in %s\nTo query it with your own lake, add it under lake.locations in the config.\n",
		res.Manifest.Name, res.Files, res.Bytes, res.Dest)
	return err
}

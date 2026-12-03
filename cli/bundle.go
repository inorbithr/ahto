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
	// The R2 trio: with these set, publish swaps the parent key for temporary credentials
	// scoped to the bucket and the bundle prefix (atlas/rfc/0044).
	envPublishAPIToken  = EnvPrefix + "PUBLISH_R2_API_TOKEN"
	envPublishAccountID = EnvPrefix + "PUBLISH_R2_ACCOUNT_ID"
	envPublishParentKey = EnvPrefix + "PUBLISH_R2_PARENT_KEY_ID"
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

// publishTempTTL is how long one set of temporary credentials lives; the source renews it.
const publishTempTTL = time.Hour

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
					"  " + envPublishAPIToken + "     Cloudflare API token (creates temporary credentials)\n" +
					"  " + envPublishAccountID + "   Cloudflare account id\n" +
					"  " + envPublishParentKey + "   parent R2 access key id\n" +
					"  " + envPublishAccessKey + "  access key id (MinIO, S3; unused with the R2 trio)\n" +
					"  " + envPublishSecretKey + "  secret access key (same)\n" +
					"  " + envPublishRegion + "     default auto\n" +
					"  " + envPublishKeyFile + "    signing key file (see `ahto bundle key`)\n\n" +
					"With the three R2 settings, publish asks Cloudflare for credentials that last " +
					"one hour (renewed during a long upload), allow only the object reads, writes and multipart calls publishing needs, reach only the bucket's objects/ and <prefix>/ keys, and signs with their session token.\n\n" +
					"--dry-run needs none of them.",
				Flags: []ucli.Flag{
					&ucli.StringFlag{Name: "prefix", Value: "crawls", Usage: "key prefix in the bucket"},
					&ucli.StringFlag{Name: "id", Usage: "bundle id, one path segment (default: UTC time of the publish)"},
					&ucli.StringFlag{Name: "name", Required: true, Usage: "what was crawled, for readers (e.g. kubernetes)"},
					&ucli.StringFlag{Name: "source", Usage: "where it came from (a public URL)"},
					&ucli.StringFlag{Name: "source-commit", Usage: "the commit that was crawled"},
					&ucli.StringFlag{Name: "ahto-version", Usage: "version that crawled it (default: this one)"},
					&ucli.IntFlag{Name: "jobs", Value: 4, Usage: "objects uploaded at once"},
					&ucli.StringFlag{Name: "state-file", Usage: "remember the last publish here; with it, publish only when a tip moved and --min-interval has passed (for a timer)"},
					&ucli.DurationFlag{Name: "min-interval", Usage: "with --state-file: least time between two publishes (0 is none)"},
					&ucli.IntFlag{Name: "keep", Value: 3, Usage: "with --state-file: bundles kept; older manifests are deleted (shared objects stay)"},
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
					bundleURLFlag("url"),
					&ucli.StringFlag{Name: "prefix", Value: "ahto", Usage: "which bundle: ahto, or languages/go"},
					&ucli.StringFlag{Name: "dir", Usage: "lake directory to install (default: <data>/bundles/<prefix>)"},
					bundleKeyFlag("key"),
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
	priv, _, err := p2p.LoadEd25519(path, true)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(cmd.Root().Writer, p2p.FormatCA(priv.Public().(ed25519.PublicKey)))
	return err
}

// publishSettings checks the environment of a real publish and says whether it uses R2
// temporary credentials (any of the three R2 settings set) or the key pair. The error names
// the missing variables and never a value.
func publishSettings(getenv func(string) string) (temp bool, err error) {
	temp = getenv(envPublishAPIToken) != "" || getenv(envPublishAccountID) != "" || getenv(envPublishParentKey) != ""
	need := []string{envPublishEndpoint, envPublishBucket, envPublishKeyFile}
	if temp {
		need = append(need, envPublishAPIToken, envPublishAccountID, envPublishParentKey)
	} else {
		need = append(need, envPublishAccessKey, envPublishSecretKey)
	}
	var missing []string
	for _, n := range need {
		if getenv(n) == "" {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		return temp, errors.New("set " + strings.Join(missing, ", ") + " (names only; see ahto bundle publish --help)")
	}
	return temp, nil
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
	var state bundle.State
	statePath := cmd.String("state-file")
	if statePath != "" {
		if state, err = bundle.LoadState(statePath); err != nil {
			return err
		}
		if due, why := state.Due(bundle.TipsOf(l.Current()), time.Now().UTC(), cmd.Duration("min-interval")); !due {
			_, err = fmt.Fprintln(out, "skipped: "+why)
			return err
		}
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
	temp, err := publishSettings(os.Getenv)
	if err != nil {
		return err
	}
	priv, _, err := p2p.LoadEd25519(os.Getenv(envPublishKeyFile), false)
	if err != nil {
		return err
	}
	region := os.Getenv(envPublishRegion)
	if region == "" {
		region = "auto"
	}
	client := &objstore.Client{
		Endpoint: os.Getenv(envPublishEndpoint), Bucket: os.Getenv(envPublishBucket), Region: region,
		Creds: objstore.Credentials{AccessKeyID: os.Getenv(envPublishAccessKey), SecretAccessKey: os.Getenv(envPublishSecretKey)},
	}
	var src *objstore.TempSource
	if temp {
		src = &objstore.TempSource{Ctx: ctx, Request: objstore.TempRequest{
			APIToken: os.Getenv(envPublishAPIToken), AccountID: os.Getenv(envPublishAccountID),
			ParentAccessKeyID: os.Getenv(envPublishParentKey), Bucket: os.Getenv(envPublishBucket),
			Prefixes: []string{"objects/", prefix + "/"}, TTL: publishTempTTL,
		}}
		// Fetch once now so a refused exchange stops the publish before any upload.
		if err := src.Start(); err != nil {
			return err
		}
		client.Source = src.Get
	}
	p := &bundle.Publisher{
		Client: client,
		Key:    priv, Dir: l.Dir(), Prefix: prefix, ID: id, Jobs: cmd.Int("jobs"), Out: out,
	}
	_, err = p.Publish(ctx, m)
	if src != nil {
		err = src.Wrap(err)
	}
	if err != nil || statePath == "" {
		return err
	}
	state = bundle.State{Tips: bundle.TipsOf(l.Current()), PublishedAt: time.Now().UTC(), IDs: state.Add(id)}
	if err := state.Save(statePath); err != nil {
		return err
	}
	// A prune that fails is reported, not fatal: the bundle is published and the next run retries.
	if state.IDs, err = p.Prune(ctx, state.IDs, cmd.Int("keep")); err != nil {
		_, _ = fmt.Fprintln(out, "prune failed, will retry next run: "+err.Error())
	}
	return state.Save(statePath)
}

// errNoBundleKey is the one "nothing to trust" case, apart from a key that does not parse.
var errNoBundleKey = errors.New("no trusted publisher key: pass --key ed25519:<base64> (repeat for more) or set " + envBundleKeys)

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
		return nil, errNoBundleKey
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

// bundleURLFlag and bundleKeyFlag are the source and trust flags of every command that
// downloads the crawl bundle (bundle fetch, setup); the caller picks the name.
func bundleURLFlag(name string) ucli.Flag {
	return &ucli.StringFlag{Name: name, Value: DefaultBundleURL, Usage: "public base URL of the bucket (http only for 127.0.0.1)"}
}

func bundleKeyFlag(name string) ucli.Flag {
	return &ucli.StringSliceFlag{Name: name, Usage: "trusted publisher public key, ed25519:<base64> (repeat for more; also " + envBundleKeys + ")"}
}

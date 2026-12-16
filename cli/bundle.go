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
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/lakedir"
	"github.com/inorbithr/ahto/src/objstore"
	"github.com/inorbithr/ahto/src/p2p"
)

// Environment names for `ahto bundle publish`. They are read with os.Getenv, not flags, so
// the secret values never show in help, in a process list or in a flag dump.
const (
	envPublishEndpoint = EnvPrefix + "PUBLISH_S3_ENDPOINT"
	envPublishBucket   = EnvPrefix + "PUBLISH_S3_BUCKET"
	envPublishRegion   = EnvPrefix + "PUBLISH_S3_REGION"
	// envPublishJurisdiction is the bucket's R2 jurisdiction (eu, us, fedramp, fedramp-high);
	// empty is the default jurisdiction. Not a secret.
	envPublishJurisdiction = EnvPrefix + "PUBLISH_R2_JURISDICTION"
	// The R2 token: its id is the S3 access key id and the SHA-256 hex of its value is the
	// secret access key (atlas/rfc/0044, 2026-12-08). The account id is no longer read by publish.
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

// publisherKey is the publisher key compiled into this build, as ed25519:<base64>. It is empty
// unless the release build sets it (scripts/build.sh does, from AHTO_BUNDLE_KEY, with
// -ldflags -X); the repository never holds a key (atlas/rfc/0044, open question 2). While
// it is empty a reader names the key with --key or AHTO_BUNDLE_TRUSTED_KEYS. When it is set
// the build trusts it with no argument, and `bundle fetch` still accepts only a bundle
// whose latest.json and manifest carry a valid signature from a trusted key, so an
// unsigned bundle is refused.
var publisherKey string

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
					"  " + envPublishAPIToken + "     Cloudflare R2 API token (Object Read and Write on the bucket)\n" +
					"  " + envPublishAccountID + "   Cloudflare account id (kept for ahto doctor)\n" +
					"  " + envPublishParentKey + "   the R2 token's id, its S3 access key id\n" +
					"  " + envPublishRegion + "     default auto\n" +
					"  " + envPublishJurisdiction + "   eu for an EU bucket (needs the .eu. endpoint)\n" +
					"  " + envPublishKeyFile + "    signing key file (see `ahto bundle key`)\n\n" +
					"Publish signs S3 requests with the token's own key pair (the id above and the SHA-256 hex of the token), so it reaches what the token is allowed on the bucket.\n\n" +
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
				Name:  "upload-apt",
				Usage: "upload a built APT repository (scripts/apt.sh) under apt/ of the publish bucket",
				Description: "Same settings and the same credentials as publish, except the signing key file " +
					"(the repository is signed by apt.sh), and it writes only under apt/. Package files go up " +
					"first and never replace one already there (the pool is cached as immutable), then the indexes, " +
					"the public key, and InRelease last, so a client never sees an index that names a file not there yet.",
				Flags: []ucli.Flag{
					&ucli.StringFlag{Name: "dir", Required: true, Usage: "the repository folder apt.sh wrote (pool/, dists/, ahto.gpg)"},
				},
				Action: bundleUploadAPT,
			},
			{
				Name:  "probe",
				Usage: "check a real bucket against the multipart assumptions of publish (issue #551)",
				Description: "Uploads two small multipart objects under objects/probe-<random>/ and prints one line per question: " +
					"does ListParts return each part's md5 ETag (resume), does CompleteMultipartUpload honour If-None-Match, " +
					"and what a failed Complete answers. Exit status is non-zero when an answer is not yes. " +
					"It aborts its open uploads and deletes the objects it stored; if a delete is refused it names the keys it leaves " +
					"(about 10 MiB; the probe lifecycle rule removes them).\n\n" +
					"Settings: " + envPublishEndpoint + ", " + envPublishBucket + ", " + envPublishAPIToken + ", " +
					envPublishParentKey + " (and " + envPublishRegion + "). The key file is not needed.",
				Action: bundleProbe,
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

// publishSettings checks the environment of a real publish: the one place that reads the
// publish settings. The error names the missing variables and never a value.
func publishSettings(getenv func(string) string) error {
	return needSettings(getenv, envPublishEndpoint, envPublishBucket, envPublishKeyFile,
		envPublishAPIToken, envPublishParentKey)
}

// needSettings is the error for the names among these that are empty.
func needSettings(getenv func(string) string, names ...string) error {
	var missing []string
	for _, n := range names {
		if getenv(n) == "" {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		return errors.New("set " + strings.Join(missing, ", ") + " (names only; see ahto bundle publish --help)")
	}
	return nil
}

// publishAPIBase is the Cloudflare API URL `ahto doctor` reads the lifecycle from; empty is the
// real one. Tests point it at a fake. Publishing does not call this API.
var publishAPIBase string

// publishClient is the bucket client of a publish, probe or apt upload. It signs with the S3
// key pair of the R2 API token: the key id is the token's id and the secret is the SHA-256 hex
// of the token, computed here and never printed or stored (objstore.TokenCredentials). The pair
// reaches what the token is allowed on its bucket; the narrower, expiring credentials of the
// REST endpoint refuse Object Read and Write tokens (#897).
func publishClient() (*objstore.Client, error) {
	region := os.Getenv(envPublishRegion)
	if region == "" {
		region = "auto"
	}
	creds, err := objstore.TokenCredentials(os.Getenv(envPublishParentKey), os.Getenv(envPublishAPIToken))
	if err != nil {
		return nil, err
	}
	return &objstore.Client{Endpoint: os.Getenv(envPublishEndpoint), Bucket: os.Getenv(envPublishBucket), Region: region, Creds: creds}, nil
}

// bundlePublish builds the manifest, then uploads it signed with the R2 token's S3 key pair.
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
	if err := refuseBarred(ctx, l); err != nil {
		return err
	}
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
	if err := publishSettings(os.Getenv); err != nil {
		return err
	}
	priv, _, err := p2p.LoadEd25519(os.Getenv(envPublishKeyFile), false)
	if err != nil {
		return err
	}
	client, err := publishClient()
	if err != nil {
		return err
	}
	p := &bundle.Publisher{
		Client: client,
		Key:    priv, Dir: l.Dir(), Prefix: prefix, ID: id, Jobs: cmd.Int("jobs"), Out: out,
	}
	_, err = p.Publish(ctx, m)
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

// refuseBarred is the bundle's way out through the one exposure rule (atlas/rfc/0062): a lake
// that holds a repository on never_share, removed or not (its rows stay until a gc), is not
// published. The error names the repository on the owner's own terminal and nothing leaves.
func refuseBarred(ctx context.Context, l *lake.Lake) error {
	cfg, _ := config.FromContext[Settings](ctx)
	if len(cfg.NeverShare) == 0 {
		return nil
	}
	never := p2p.NewShares(nil)
	if err := never.SetNever(cfg.NeverShare); err != nil {
		return err
	}
	c, err := crawl.LoadCatalog(l)
	if err != nil {
		return err
	}
	for _, r := range c.Repos() {
		if never.Barred(r.IdentityKey) {
			return fmt.Errorf("bundle: the lake holds %s, which is on never_share: it is not published (atlas/rfc/0062)", r.IdentityKey)
		}
	}
	return nil
}

// errNoBundleKey is the one "nothing to trust" case, apart from a key that does not parse.
var errNoBundleKey = errors.New("no trusted publisher key: pass --key ed25519:<base64> (repeat for more) or set " + envBundleKeys)

// bundleKeys is every key `bundle fetch` trusts: the flag, the environment, then the build's.
func bundleKeys(flag []string) ([]ed25519.PublicKey, error) {
	all := append([]string(nil), flag...)
	all = append(all, keyList(os.Getenv(envBundleKeys))...)
	all = append(all, compiledKeys()...)
	var keys []ed25519.PublicKey
	for _, k := range all {
		pub, err := p2p.ParseCA(k)
		if err != nil {
			return nil, err
		}
		keys = append(keys, pub)
	}
	// One key signs bundles and releases, so one revoked list covers both (RFC 0054).
	revoked, err := compiledRevoked()
	if err != nil {
		return nil, fmt.Errorf("this build's revoked list is unreadable: %w", err)
	}
	left := bundle.Unrevoked(keys, revoked)
	if len(left) == 0 {
		if len(keys) > 0 {
			return nil, errors.New("every publisher key given is on this build's revoked list; get a build with the new key (CREDENTIALS.md, section: If the publisher key leaks)")
		}
		return nil, errNoBundleKey
	}
	keys = left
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

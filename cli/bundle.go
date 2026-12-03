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
)

// BundleCommand is `ahto bundle`: publish a crawl as a signed, downloadable bundle
// (atlas/rfc/0044, Part B).
func BundleCommand() *ucli.Command {
	return &ucli.Command{
		Name:     "bundle",
		Usage:    "publish a crawled lake as a signed bundle to S3-compatible storage",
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
					&ucli.StringFlag{Name: "state-file", Usage: "remember the last publish here; with it, publish only when a tip moved and --min-interval has passed (for a timer)"},
					&ucli.DurationFlag{Name: "min-interval", Usage: "with --state-file: least time between two publishes (0 is none)"},
					&ucli.IntFlag{Name: "keep", Value: 3, Usage: "with --state-file: bundles kept; older manifests are deleted (shared objects stay)"},
					&ucli.BoolFlag{Name: "dry-run", Usage: "print what would be uploaded and send nothing"},
				},
				Action: bundlePublish,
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
	if _, err = p.Publish(ctx, m); err != nil || statePath == "" {
		return err
	}
	state = bundle.State{Tips: bundle.TipsOf(l.Current()), PublishedAt: time.Now().UTC(), IDs: append(state.IDs, id)}
	if err := state.Save(statePath); err != nil {
		return err
	}
	// A prune that fails is reported, not fatal: the bundle is published and the next run retries.
	if state.IDs, err = p.Prune(ctx, state.IDs, cmd.Int("keep")); err != nil {
		_, _ = fmt.Fprintln(out, "prune failed, will retry next run: "+err.Error())
	}
	return state.Save(statePath)
}

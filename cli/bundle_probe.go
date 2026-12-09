package cli

import (
	"context"
	"fmt"
	"os"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/objstore"
)

// bundleProbe is `ahto bundle probe`: the live check of issue #551. It answers, against the
// real bucket, whether ListParts returns the md5 ETag resume matches, whether CompleteMultipartUpload
// honours If-None-Match, and what a failed Complete looks like (objstore.Probe).
func bundleProbe(ctx context.Context, cmd *ucli.Command) error {
	out := cmd.Root().Writer
	if out == nil {
		out = os.Stdout
	}
	if err := needSettings(os.Getenv, envPublishEndpoint, envPublishBucket,
		envPublishAPIToken, envPublishParentKey); err != nil {
		return err
	}
	client, err := publishClient()
	if err != nil {
		return err
	}
	res := objstore.Probe(ctx, client, "objects/")
	for _, r := range res {
		if _, err := fmt.Fprintln(out, r); err != nil {
			return err
		}
	}
	return probeVerdict(res)
}

// probeVerdict is an error when any answer is "no" or "unknown" for a question whose
// answer the publisher relies on, so a release job can fail on it. The resume question is
// the exception for "no": a server that lists no usable ETag only makes resume resend parts. Cleanup left-overs are
// reported but do not fail the run: a token without delete rights leaves them.
func probeVerdict(res []objstore.ProbeResult) error {
	for _, r := range res {
		if r.Question == objstore.QuestionCleanup {
			continue
		}
		if r.Question == objstore.QuestionListChecksum && r.Answer == "no" {
			continue
		}
		if r.Answer != "yes" {
			return fmt.Errorf("probe: %s: %s", r.Question, r.Answer)
		}
	}
	return nil
}

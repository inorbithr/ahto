package cli

import (
	"context"
	"os"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/bundle"
)

// bundleUploadAPT is `ahto bundle upload-apt`: it sends the repository scripts/apt.sh built.
func bundleUploadAPT(ctx context.Context, cmd *ucli.Command) error {
	if err := needSettings(os.Getenv, envPublishEndpoint, envPublishBucket,
		envPublishAPIToken, envPublishAccountID, envPublishParentKey); err != nil {
		return err
	}
	out := cmd.Root().Writer
	if out == nil {
		out = os.Stdout
	}
	client, src, err := publishClient(ctx, bundle.APTPrefix+"/")
	if err != nil {
		return err
	}
	return src.Wrap(bundle.UploadAPT(ctx, client, cmd.String("dir"), out))
}

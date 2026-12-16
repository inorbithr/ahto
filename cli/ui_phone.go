package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"
	"google.golang.org/protobuf/types/known/durationpb"
	"rsc.io/qr"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/ui"
)

// Phone sign-in (atlas/rfc/0047, "Phone sign-in", issue #1265). The one-time code of
// `ahto ui` is loopback only and stays so. A phone joins through an invite link instead:
// `ahto ui --phone` has the owner's session make a member invite and prints its link and
// a QR of it. The phone opens the link, accepts the invite and registers a passkey whose
// relying party is the https origin in the link.

// phoneInviteTTL is how long the QR works; the invite is the bearer secret in it.
const phoneInviteTTL = 10 * time.Minute

// stdoutTTY says whether stdout is a terminal (ui.Terminal, the one detector: not a pipe, a log,
// /dev/null or `docker exec` without a tty); a variable so a test can say yes.
var stdoutTTY = func() bool { return ui.Terminal(os.Stdout) != nil }

// phoneOrigin is the https origin the phone reaches the gateway at: --url, else the first
// https origin in protocol.origins. It must be listed there, since the gateway refuses a
// passkey from any other origin.
func phoneOrigin(origins []string, url string) (string, error) {
	url = strings.TrimRight(url, "/")
	if url == "" {
		for _, o := range origins {
			if strings.HasPrefix(o, "https://") {
				return o, nil
			}
		}
		return "", errors.New("ui --phone: no https origin in protocol.origins; list the origin the phone opens, an https one, there")
	}
	if !strings.HasPrefix(url, "https://") || !slices.Contains(origins, url) {
		return "", fmt.Errorf("ui --phone: %s is not an https origin listed in protocol.origins; a passkey works only from a listed one", url)
	}
	return url, nil
}

// phoneLink is the link the QR carries: the origin and the invite token in the fragment, so
// no server, proxy or log sees the token.
func phoneLink(origin, token string) string { return origin + "/#invite=" + token }

// printQR draws text as a QR code of half-block characters, two rows to a line, with a
// four-module quiet zone. The light modules are the ink, the usual terminal form: on a
// dark terminal that is a normal code, on a light one an inverted code, which phone
// cameras read as well.
func printQR(w io.Writer, text string) error {
	c, err := qr.Encode(text, qr.M)
	if err != nil {
		return err
	}
	const quiet = 4
	dark := func(x, y int) bool { return x >= 0 && y >= 0 && x < c.Size && y < c.Size && c.Black(x, y) }
	var b strings.Builder
	for y := -quiet; y < c.Size+quiet; y += 2 {
		for x := -quiet; x < c.Size+quiet; x++ {
			switch top, bot := !dark(x, y), !dark(x, y+1); {
			case top && bot:
				b.WriteRune('█')
			case top:
				b.WriteRune('▀')
			case bot:
				b.WriteRune('▄')
			default:
				b.WriteRune(' ')
			}
		}
		b.WriteByte('\n')
	}
	_, err = io.WriteString(w, b.String())
	return err
}

// uiPhone makes a member invite as this node's owner and prints its link and QR.
func uiPhone(ctx context.Context, cmd *ucli.Command, base string) error {
	cfg, _ := config.FromContext[Settings](ctx)
	origin, err := phoneOrigin(cfg.Protocol.Origins, cmd.String("url"))
	if err != nil {
		return err
	}
	if !stdoutTTY() {
		return errors.New("ui --phone: stdout is not a terminal; the QR carries a sign-in secret and is not written to a pipe or a log")
	}
	session, err := ownerSession(ctx, base)
	if err != nil {
		return err
	}
	var inv identityv1.CreateInviteResponse
	req := &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER, Ttl: durationpb.New(phoneInviteTTL)}
	if _, err := callProto(ctx, http.MethodPost, base+"/v1/identity/invites", session, req, &inv); err != nil {
		return fmt.Errorf("ui --phone: could not make the invite: %w", err)
	}
	w := cmd.Root().Writer
	link := phoneLink(origin, inv.GetToken())
	if err := printQR(w, link); err != nil {
		return fmt.Errorf("ui --phone: %w", err)
	}
	_, _ = fmt.Fprintf(w, "Scan with the phone; it joins as a member and registers a passkey.\nlink: %s (works once, until %s)\n",
		link, inv.GetInvite().GetExpiresAt().AsTime().Local().Format(time.TimeOnly))
	return nil
}

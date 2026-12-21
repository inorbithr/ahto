package provider

import (
	"context"
	"errors"
	"time"

	"golang.org/x/oauth2"

	"github.com/inorbithr/ahto/src/forge"
)

// Device is one started device authorization (RFC 8628, atlas/rfc/0059): what the person is
// shown, and the code the gateway polls with. The device code is a secret that stays in the
// gateway; it prints ***.
type Device struct {
	// UserCode is what the person types at VerificationURI.
	UserCode        string
	VerificationURI string
	// Expiry is when the codes stop working.
	Expiry time.Time
	// Interval is the least wait between polls (the provider's, at least 5 seconds when it
	// sends none).
	Interval time.Duration

	code forge.Secret
}

// String and GoString hide the device code: fmt cannot call Secret's own String on an
// unexported field, so Device prints itself.
func (d *Device) String() string {
	return "device{user_code:" + d.UserCode + " code:***}"
}

// GoString is String.
func (d *Device) GoString() string { return d.String() }

// DeviceFlow is a provider that signs a person in by a code typed at the provider's page, with
// no client secret and no return address. Only GitHub is one.
type DeviceFlow interface {
	// StartDevice asks the provider for a device code.
	StartDevice(ctx context.Context) (*Device, error)
	// AwaitDevice polls until the person has entered the code and answers who they are. It
	// respects the interval and slow_down, and ends with ErrDeviceDenied, ErrDeviceExpired or
	// the context's error.
	AwaitDevice(ctx context.Context, d *Device) (*Identity, error)
}

var _ DeviceFlow = (*GitHub)(nil)

// deviceOAuth is the oauth2 configuration with no client secret: the device flow sends none, even from a node that holds one.
func (g *GitHub) deviceOAuth() *oauth2.Config {
	c := g.oauth("")
	c.ClientSecret = ""
	return c
}

// StartDevice is POST /login/device/code with the client id and the scopes: no secret.
func (g *GitHub) StartDevice(ctx context.Context) (*Device, error) {
	if g.cfg.ClientID == "" {
		return nil, fail(NameGitHub, ErrStart, "no client id")
	}
	da, err := g.deviceOAuth().DeviceAuth(context.WithValue(ctx, oauth2.HTTPClient, g.cfg.client()))
	if err != nil {
		return nil, fail(NameGitHub, ErrExchange, retrieveReason(err))
	}
	if da.DeviceCode == "" || da.UserCode == "" || da.VerificationURI == "" {
		return nil, fail(NameGitHub, ErrExchange, "the device answer is incomplete", da.DeviceCode)
	}
	interval := time.Duration(da.Interval) * time.Second
	if interval <= 0 {
		interval = 5 * time.Second // RFC 8628, 3.2: a client uses 5 when none is given
	}
	return &Device{
		UserCode: da.UserCode, VerificationURI: da.VerificationURI, Expiry: da.Expiry,
		Interval: interval, code: forge.Secret(da.DeviceCode),
	}, nil
}

// AwaitDevice polls POST /login/oauth/access_token with the device grant. oauth2 handles
// authorization_pending, the interval and slow_down (+5 seconds, for this and every later
// poll), and stops at the code's expiry; access_denied and expired_token end it. The access
// token then reads the account exactly as the code flow does.
func (g *GitHub) AwaitDevice(ctx context.Context, d *Device) (*Identity, error) {
	da := &oauth2.DeviceAuthResponse{DeviceCode: d.code.Reveal(), Expiry: d.Expiry, Interval: int64(d.Interval / time.Second)}
	tok, err := g.deviceOAuth().DeviceAccessToken(context.WithValue(ctx, oauth2.HTTPClient, g.cfg.client()), da)
	secrets := []string{d.code.Reveal()}
	if err != nil {
		var re *oauth2.RetrieveError
		switch {
		case errors.As(err, &re) && re.ErrorCode == "access_denied":
			return nil, fail(NameGitHub, ErrDeviceDenied, "", secrets...)
		case errors.As(err, &re) && re.ErrorCode == "expired_token":
			return nil, fail(NameGitHub, ErrDeviceExpired, "", secrets...)
		case ctx.Err() != nil:
			return nil, ctx.Err() // the caller's own end: a cancel, or its deadline
		case errors.As(err, &re):
			return nil, fail(NameGitHub, ErrExchange, retrieveReason(err), secrets...)
		case !d.Expiry.IsZero() && !time.Now().Before(d.Expiry):
			return nil, fail(NameGitHub, ErrDeviceExpired, "", secrets...) // the code's own time ran out
		}
		return nil, fail(NameGitHub, ErrUnreachable, "", secrets...) // an HTTP timeout or a network error is not an expiry
	}
	if tok.AccessToken == "" {
		return nil, fail(NameGitHub, ErrExchange, "the answer has no access token")
	}
	return g.account(ctx, tok.AccessToken, secrets)
}

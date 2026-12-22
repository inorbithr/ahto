package identity

import (
	"github.com/inorbithr/ahto/src/forge"
	"github.com/inorbithr/ahto/src/identity/provider"
)

// The ahto sign-in apps built into a release (atlas/rfc/0059, 2026-12-21). A client id is
// public, so the two are in this one place (variables, so a test can set them); the Google desktop app's secret is not:
// the release build sets builtInGoogleSecret with -ldflags -X from the CI secret
// AHTO_GOOGLE_CLIENT_SECRET (scripts/build.sh) and the repository never holds it. GitHub's
// device flow needs no secret. A client id from the network's rules, or from
// identity.sso.<provider>.client_id, wins over these; a client_secret_file wins over the secret.
var (
	// builtInGoogleClientID is the client id of ahto's Google desktop app; empty until the owner registers it.
	builtInGoogleClientID = ""
	// builtInGitHubClientID is the client id of ahto's GitHub app (device flow on); empty until the owner registers it.
	builtInGitHubClientID = ""
)

// builtInGoogleSecret is set at release build time (-X github.com/inorbithr/ahto/src/identity.builtInGoogleSecret=...).
// It is empty in a build from source. Nothing prints it.
var builtInGoogleSecret string

// BuiltInClientID is the build's own client id for a provider name, "" for none.
func BuiltInClientID(name string) string {
	switch name {
	case provider.NameGoogle:
		return builtInGoogleClientID
	case provider.NameGitHub:
		return builtInGitHubClientID
	}
	return ""
}

// builtInSecret is the secret this build carries for a provider name, "" for none.
func builtInSecret(name string) forge.Secret {
	if name == provider.NameGoogle {
		return forge.Secret(builtInGoogleSecret)
	}
	return ""
}

// ClientIDFor is the provider's public client id: the setting, else the build's own.
func (p SSOProvider) ClientIDFor(name string) string {
	if p.ClientID != "" {
		return p.ClientID
	}
	return BuiltInClientID(name)
}

// Secret is the provider's client secret: the file the setting names, else the one built into
// this release (Google only). "" and no error means none, and the provider is off unless it
// signs in by a code (GitHub).
func (p SSOProvider) Secret(name string) (forge.Secret, error) {
	sec, err := p.ReadClientSecret("identity.sso." + name)
	if err != nil || sec != "" {
		return sec, err
	}
	return builtInSecret(name), nil
}

// SecretSource says where a provider's secret comes from, for `ahto version`: "file", "built in" or
// "none". It never holds the secret.
func (p SSOProvider) SecretSource(name string) string {
	switch {
	case p.ClientSecretFile != "":
		return "file"
	case builtInSecret(name) != "":
		return "built in"
	}
	return "none"
}

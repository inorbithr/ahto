package identity

import (
	"errors"
	"fmt"

	"github.com/inorbithr/ahto/src/adapters"
	"github.com/inorbithr/ahto/src/forge"
)

// Settings is the identity section of the node's settings (atlas/rfc/0059, section 5).
type Settings struct {
	// SSO is the company sign-in providers. Everything else about them (the client ids, the
	// allowed domains, the organisation rules) is signed into the network's log, not set here.
	SSO SSO `yaml:"sso"`

	// OwnerKeyFile names an Ed25519 key file (the format of the node key, mode 0600) that
	// the owner bound to the node's owner as a credential. The command line signs in with
	// it instead of the node key, so a node key that was revoked locks nobody out (ADR 0087).
	// Empty, the node key signs in. `ahto identity add-key --new-key <file>` makes the file.
	OwnerKeyFile string `yaml:"owner_key_file"`

	// GatewayPeer and GatewayNetwork pin the gateway `ahto setup --identity on` admits an
	// agent key at, when the gateway runs elsewhere on this machine (in a container): its
	// peer id (`ahto p2p id --network <n>`, run where the gateway is) and its network's
	// fingerprint (`ahto p2p network --network <n>`). The owner key signs only for a gateway
	// that names both. The flags --gateway-peer and --gateway-network override them.
	GatewayPeer    string `yaml:"gateway_peer"`
	GatewayNetwork string `yaml:"gateway_network"`
}

// SSO is identity.sso: one entry per provider, off until its secret file is set.
type SSO struct {
	Google SSOProvider `yaml:"google"`
	GitHub SSOProvider `yaml:"github"`
}

// SSOProvider is one provider's node-local setting.
type SSOProvider struct {
	// ClientSecretFile is a file that holds the provider's OAuth client secret, as
	// lake.webhook.secret_file holds the webhook's. The secret never goes in the log or the
	// config, so the config can be shared or committed. Empty leaves the provider off.
	ClientSecretFile string `yaml:"client_secret_file"`
	// ClientID is the provider's public OAuth client id. A network founded on this node writes it
	// into its first sign-in rules (RFC 0059, "a fresh Mac from day one"); a network's later rules
	// carry their own. Empty is the build's own app (BuiltInClientID), which is empty in a build
	// from source; with neither, the provider is left out of the founding rules.
	ClientID string `yaml:"client_id"`
	// Device makes GitHub sign people in by a code typed at github.com (RFC 8628) even when a
	// client secret is set. Without a secret it always does. Ignored for Google.
	Device bool `yaml:"device"`
}

// ReadClientSecret reads the provider's client secret: "" and no error when the file is not
// set (the provider is off). A file that is set and cannot be read, or is empty, is an
// error that names the file and never holds its text.
func (p SSOProvider) ReadClientSecret(key string) (forge.Secret, error) {
	if p.ClientSecretFile == "" {
		return "", nil
	}
	v, err := adapters.Secret{File: p.ClientSecretFile}.Read()
	if err != nil {
		return "", fmt.Errorf("%s: %w", key, err)
	}
	if v == "" {
		return "", errors.New(key + ": " + p.ClientSecretFile + " is empty")
	}
	return forge.Secret(v), nil
}

// Command rekey-live is the helper of scripts/rekey-live.sh. `ahto ui` only signs in at the
// node's own gateway; the script needs an admin session on each of three nodes, and only the
// founder's key is a credential, so this signs in at a follower's gateway with the founder's
// key (identity.SignInHTTP, which still refuses a challenge for another peer) and prints the
// session secret.
//
//	rekey-live <signing key file> <gateway base url> <that node's own key file>
//
// With "future" it dates an unsigned entry ten minutes ahead and signs it, to show that the
// log refuses an entry past the wall-clock bound:
//
//	rekey-live future <key file> <network id> <draft base64>
//
// With "join" it redeems an invite with a device key made in a new key file (a tester's, docs/identity.md) over the
// gateway's HTTP routes, signs in with it and prints the session secret; the audience of the sign-in challenge
// is taken as the gateway's own peer id (trust on first use):
//
//	rekey-live join <gateway base url> <invite token> <new key file>
package main

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"net/http"
	"os"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/p2p"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "rekey-live:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 && args[0] == "future" {
		return future(args[1:])
	}
	if len(args) > 0 && args[0] == "join" {
		return join(args[1:])
	}
	if len(args) != 3 {
		return fmt.Errorf("usage: rekey-live <signing key file> <gateway base url> <node key file>")
	}
	k, _, err := p2p.LoadEd25519(args[0], false)
	if err != nil {
		return err
	}
	_, peer, err := p2p.LoadEd25519(args[2], false)
	if err != nil {
		return err
	}
	session, err := identity.SignInHTTP(context.Background(), args[1], k, "", peer.String())
	if err != nil {
		return err
	}
	_, err = fmt.Println(session)
	return err
}

// timeAt is where an entry body holds its time: after the version, kind, flags and the index.
const timeAt = 11

// future dates the draft ten minutes ahead of now and signs it with the key, as a guardian or
// the new CA signs offline. Its signature is good; only its date is not.
func future(args []string) error {
	if len(args) != 3 {
		return fmt.Errorf("usage: rekey-live future <key file> <network id> <draft base64>")
	}
	k, _, err := p2p.LoadEd25519(args[0], false)
	if err != nil {
		return err
	}
	draft, err := base64.StdEncoding.DecodeString(args[2])
	if err != nil {
		return err
	}
	if len(draft) < timeAt+8 {
		return fmt.Errorf("the draft is too short")
	}
	binary.BigEndian.PutUint64(draft[timeAt:], uint64(time.Now().Add(10*time.Minute).Unix())) //nolint:gosec // a future time
	raw, err := p2p.SignOffline(args[1], k, draft)
	if err != nil {
		return err
	}
	_, err = fmt.Println(base64.StdEncoding.EncodeToString(raw))
	return err
}

// join accepts the invite with a device key made at keyFile, and signs in with it.
func join(args []string) error {
	if len(args) != 3 {
		return fmt.Errorf("usage: rekey-live join <gateway base url> <invite token> <new key file>")
	}
	ctx := context.Background()
	base, token := args[0], args[1]
	k, _, err := p2p.LoadEd25519(args[2], true)
	if err != nil {
		return err
	}
	var ch identityv1.CreateSignInChallengeResponse
	if _, err := identity.CallJSON(ctx, http.MethodPost, base+"/v1/identity/signin/challenge", "", &identityv1.CreateSignInChallengeRequest{}, &ch); err != nil {
		return err
	}
	key, sig, err := identity.SignPossession(k, ch.GetNetworkFingerprint(), ch.GetNonce())
	if err != nil {
		return err
	}
	in := &identityv1.AcceptInviteRequest{Token: token, Nonce: ch.GetNonce(), Credential: &identityv1.NewCredential{
		Key: &identityv1.NewCredential_DeviceKey{DeviceKey: &identityv1.DeviceKey{KeyType: identityv1.KeyType(key[0]), PublicKey: key[1:], Signature: sig}}}}
	if _, err := identity.CallJSON(ctx, http.MethodPost, base+"/v1/identity/invites/accept", "", in, &identityv1.AcceptInviteResponse{}); err != nil {
		return err
	}
	session, err := identity.SignInHTTP(ctx, base, k, "", ch.GetAudience())
	if err != nil {
		return err
	}
	_, err = fmt.Println(session)
	return err
}

// Command rekey-live signs a sign-in challenge of one gateway with a node key, for
// scripts/rekey-live.sh. `ahto ui` only signs for the node's own gateway; the script needs an
// admin session on each of three nodes, and only the founder's key is a credential, so this
// signs the challenge a follower made with the founder's key. It prints a sign-in request body.
//
//	rekey-live <key file> <fingerprint> <nonce base64> <audience peer id>
//
// With "future" it dates an unsigned entry ten minutes ahead and signs it, to show that the
// log refuses an entry past the wall-clock bound:
//
//	rekey-live future <key file> <network id> <draft base64>
package main

import (
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"os"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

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
	if len(args) != 4 {
		return fmt.Errorf("usage: rekey-live <key file> <fingerprint> <nonce base64> <audience>")
	}
	pk, _, err := p2p.LoadKey(args[0], false)
	if err != nil {
		return err
	}
	k, err := p2p.Ed25519(pk)
	if err != nil {
		return err
	}
	nonce, err := base64.StdEncoding.DecodeString(args[2])
	if err != nil {
		return err
	}
	proof, err := identity.SignKeyChallenge(k, args[1], nonce, "", args[3])
	if err != nil {
		return err
	}
	b, err := protojson.Marshal(&identityv1.VerifySignInRequest{Nonce: nonce, Proof: &identityv1.VerifySignInRequest_Key{Key: proof}})
	if err != nil {
		return err
	}
	_, err = fmt.Printf("%s\n", b)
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
	pk, _, err := p2p.LoadKey(args[0], false)
	if err != nil {
		return err
	}
	k, err := p2p.Ed25519(pk)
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

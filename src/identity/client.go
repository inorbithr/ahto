package identity

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/internal/loopback"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
)

// ErrOtherNetwork is SignIn's error for a gateway whose challenge names another network
// than the one asked for: nothing was signed.
var ErrOtherNetwork = status.Error(codes.PermissionDenied, "the gateway serves another network")

// ErrOtherPeer is SignIn's error for a gateway whose challenge names another node than the
// one asked for, as a node relaying another's challenge does: nothing was signed.
var ErrOtherPeer = status.Error(codes.PermissionDenied, "the challenge is for another node than the one dialed")

// SignIn signs in at the gateway behind cc with the device key k, the way `ahto ui` and
// a gateway calling a peer do (RFC 0030), and answers the session secret to send in the
// protocol.SessionHeader metadata of later calls. peer is the peer id of the node meant: a
// challenge that names another audience is refused before k signs anything, so a gateway
// that relays another node's challenge never gets a signature to sign in there with. With
// network set, a gateway whose challenge names another network fingerprint is refused the
// same way. A gateway with identity off answers FAILED_PRECONDITION, which SignIn returns
// as is. A member with no genesis answers ErrNoGenesis (NOT_FOUND).
func SignIn(ctx context.Context, cc grpc.ClientConnInterface, k crypto.Signer, network, peer string) (string, error) {
	c := identityv1.NewIdentityServiceClient(cc)
	ch, err := c.CreateSignInChallenge(ctx, &identityv1.CreateSignInChallengeRequest{})
	if err != nil {
		return "", err
	}
	proof, err := proveChallenge(ch, k, network, peer)
	if err != nil {
		return "", err
	}
	var md metadata.MD
	req := &identityv1.VerifySignInRequest{Nonce: ch.GetNonce(), Proof: &identityv1.VerifySignInRequest_Key{Key: proof}}
	if _, err := c.VerifySignIn(ctx, req, grpc.Header(&md)); err != nil {
		return "", err
	}
	v := md.Get(protocol.SessionHeader)
	if len(v) == 0 || v[0] == "" {
		return "", fmt.Errorf("identity: the gateway signed in without a session")
	}
	return v[0], nil
}

// SignPossession is k's proof that it holds its key, for a challenge of the network with
// this fingerprint and this nonce: the key as the log keeps it (type byte first) and the
// signature over SHA-256(PossessionText) that AddCredential and AcceptInvite check.
func SignPossession(k crypto.Signer, fingerprint string, nonce []byte) (key, sig []byte, err error) {
	if key, err = p2p.KeyV2(k); err != nil {
		return nil, nil, err
	}
	digest := sha256.Sum256(PossessionText(fingerprint, nonce, key))
	sig, err = k.Sign(rand.Reader, digest[:], crypto.Hash(0))
	return key, sig, err
}

// JoinWithKey joins the network behind cc with the invite token and the device key k, which
// proves it holds the key over a challenge of the gateway (PossessionText). The new person
// holds the role the invite names. The session the join opens is dropped: sign in with k.
func JoinWithKey(ctx context.Context, cc grpc.ClientConnInterface, k crypto.Signer, token, code string) error {
	c := identityv1.NewIdentityServiceClient(cc)
	ch, err := c.CreateSignInChallenge(ctx, &identityv1.CreateSignInChallengeRequest{})
	if err != nil {
		return err
	}
	key, sig, err := SignPossession(k, ch.GetNetworkFingerprint(), ch.GetNonce())
	if err != nil {
		return err
	}
	_, err = c.AcceptInvite(ctx, &identityv1.AcceptInviteRequest{
		Token: token, Nonce: ch.GetNonce(), Code: code,
		Credential: &identityv1.NewCredential{Key: &identityv1.NewCredential_DeviceKey{DeviceKey: &identityv1.DeviceKey{
			KeyType: identityv1.KeyType(key[0]), PublicKey: key[1:], Signature: sig,
		}}},
	})
	return err
}

// JoinHTTP is JoinWithKey over the gateway's HTTP/JSON routes at base: the person with the
// device key k redeems the invite token, proving possession over a challenge of the gateway.
// It answers the gateway's audience (its own peer id, from that challenge) so the caller can
// sign in next and pin it. A peer given (a pinned peer id) is checked against the audience first. The session the join opens is dropped: sign in with k.
//
// code is the invite's second factor, when the sender gave one: it goes in AcceptInviteRequest.code,
// as in JoinWithKey, and is never put in an error or a log line here.
func JoinHTTP(ctx context.Context, base string, k crypto.Signer, token, code, peer string) (audience string, err error) {
	ch, err := fetchChallengeHTTP(ctx, base)
	if err != nil {
		return "", err
	}
	if peer != "" && ch.GetAudience() != peer {
		return "", ErrOtherPeer // before k signs anything and before the invite is spent
	}
	key, sig, err := SignPossession(k, ch.GetNetworkFingerprint(), ch.GetNonce())
	if err != nil {
		return "", err
	}
	in := &identityv1.AcceptInviteRequest{Token: token, Nonce: ch.GetNonce(), Code: code, Credential: &identityv1.NewCredential{
		Key: &identityv1.NewCredential_DeviceKey{DeviceKey: &identityv1.DeviceKey{KeyType: identityv1.KeyType(key[0]), PublicKey: key[1:], Signature: sig}}}}
	body, err := protojson.Marshal(in)
	if err != nil {
		return "", err
	}
	if _, err := callBody(ctx, http.MethodPost, base+"/v1/identity/invites/accept", "", body, &identityv1.AcceptInviteResponse{}); err != nil {
		return "", err
	}
	return ch.GetAudience(), nil
}

// AudienceHTTP is the peer id the gateway at base names as the audience of its sign-in
// challenges: what a client with no pinned peer trusts on first use.
func AudienceHTTP(ctx context.Context, base string) (string, error) {
	ch, err := fetchChallengeHTTP(ctx, base)
	if err != nil {
		return "", err
	}
	return ch.GetAudience(), nil
}

// SignInHTTP is SignIn over the gateway's HTTP/JSON routes at base (for example
// http://127.0.0.1:8080): the same checks of network and peer before k signs, and the
// session secret from the session cookie the gateway sets. A refusal is an error carrying
// the HTTP status and the gateway's message.
func SignInHTTP(ctx context.Context, base string, k crypto.Signer, network, peer string) (string, error) {
	session, _, err := SignInHTTPNetwork(ctx, base, k, network, peer)
	return session, err
}

// SignInHTTPNetwork is SignInHTTP that also answers the network fingerprint the challenge
// named, the one k signed into (it is public, never a key or a session). It is answered
// too when the sign-in fails after the challenge was accepted.
func SignInHTTPNetwork(ctx context.Context, base string, k crypto.Signer, network, peer string) (session, fingerprint string, err error) {
	ch, proof, err := challengeProofHTTP(ctx, base, k, network, peer)
	if err != nil {
		return "", "", err
	}
	fingerprint = ch.GetNetworkFingerprint()
	req := &identityv1.VerifySignInRequest{Nonce: ch.GetNonce(), Proof: &identityv1.VerifySignInRequest_Key{Key: proof}}
	session, err = CallJSON(ctx, http.MethodPost, base+"/v1/identity/signin", "", req, &identityv1.VerifySignInResponse{})
	if err != nil {
		return "", fingerprint, err
	}
	if session == "" {
		return "", fingerprint, fmt.Errorf("identity: the gateway signed in without a session")
	}
	return session, fingerprint, nil
}

// ChallengeProofHTTP is the first half of SignInHTTP: it asks the gateway at base for a
// sign-in challenge, makes the same checks of network and peer, and answers the nonce and
// the proof k signs. The caller sends them to the route it wants (the sign-in, or the
// one-time code of `ahto ui`).
func ChallengeProofHTTP(ctx context.Context, base string, k crypto.Signer, network, peer string) ([]byte, *identityv1.KeySignature, error) {
	ch, proof, err := challengeProofHTTP(ctx, base, k, network, peer)
	if err != nil {
		return nil, nil, err
	}
	return ch.GetNonce(), proof, nil
}

// fetchChallengeHTTP asks the gateway at base for a sign-in challenge: the one request
// every HTTP sign-in, join and audience lookup starts with.
func fetchChallengeHTTP(ctx context.Context, base string) (*identityv1.CreateSignInChallengeResponse, error) {
	ch := &identityv1.CreateSignInChallengeResponse{}
	if _, err := CallJSON(ctx, http.MethodPost, base+"/v1/identity/signin/challenge", "", &identityv1.CreateSignInChallengeRequest{}, ch); err != nil {
		return nil, err
	}
	return ch, nil
}

// challengeProofHTTP is the fetch and the checks shared by SignInHTTPNetwork and
// ChallengeProofHTTP: it answers the challenge with k's proof for it.
func challengeProofHTTP(ctx context.Context, base string, k crypto.Signer, network, peer string) (*identityv1.CreateSignInChallengeResponse, *identityv1.KeySignature, error) {
	ch, err := fetchChallengeHTTP(ctx, base)
	if err != nil {
		return nil, nil, err
	}
	proof, err := proveChallenge(ch, k, network, peer)
	if err != nil {
		return nil, nil, err
	}
	return ch, proof, nil
}

// proveChallenge checks that ch is for the network and the peer asked for, before k signs
// anything, and answers k's proof. No Origin header goes out (gRPC, or HTTP from a program),
// so the challenge is bound to the empty origin.
func proveChallenge(ch *identityv1.CreateSignInChallengeResponse, k crypto.Signer, network, peer string) (*identityv1.KeySignature, error) {
	if network != "" && ch.GetNetworkFingerprint() != network {
		return nil, ErrOtherNetwork
	}
	if peer == "" || ch.GetAudience() != peer {
		return nil, ErrOtherPeer
	}
	return SignKeyChallenge(k, ch.GetNetworkFingerprint(), ch.GetNonce(), "", peer)
}

// noRedirect is the client of every call here: it never follows a redirect, so a gateway (or
// whoever answers for it) cannot send the invite token, a proof or the session header on to
// another host, or from https to http. The redirect's own status is then the error.
var noRedirect = &http.Client{
	Timeout:       30 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// GatewayBase checks the base URL of a remote gateway a person typed: http or https with a
// host, and https unless the host is this machine or insecure is set (an invite token and a
// session secret would cross the network in clear). It answers the URL without a trailing slash.
func GatewayBase(raw string, insecure bool) (string, error) {
	raw = strings.TrimRight(raw, "/")
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("%q is not the gateway's http(s) base URL", raw)
	}
	if !insecure && !loopback.HTTPSOrLocal(u) {
		return "", fmt.Errorf("%s is plain http to another machine: the invite and the session secret would cross the network in clear; use the https URL (a lab may pass --insecure-http)", raw)
	}
	return raw, nil
}

// StatusError is a gateway's answer other than 200: its HTTP status and what it said.
type StatusError struct {
	Status  int
	Message string
	// Code is the gateway's problem code in snake case, for example "failed_precondition"; ""
	// when the answer was not a problem.
	Code string
}

func (e *StatusError) Error() string { return e.Message }

// CallJSON sends in (nil for none) to url as protobuf JSON with method, as the session whose
// secret is given ("" for none, sent in the session header), reads the answer into out and
// returns the session secret the gateway set in its session cookie, "" for none. A refusal
// is a *StatusError carrying the HTTP status and the gateway's problem message.
func CallJSON(ctx context.Context, method, url, session string, in, out proto.Message) (string, error) {
	var b []byte
	if in != nil {
		var err error
		if b, err = protojson.Marshal(in); err != nil {
			return "", err
		}
	}
	return callBody(ctx, method, url, session, b, out)
}

// callBody is CallJSON with the request body already made (nil for none).
func callBody(ctx context.Context, method, url, session string, body []byte, out proto.Message) (string, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rd)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if session != "" {
		req.Header.Set(protocol.SessionHeader, session) // not a browser: the header, not the cookie
	}
	res, err := noRedirect.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = res.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if res.StatusCode != http.StatusOK {
		var p protocol.Problem
		if json.Unmarshal(answer, &p) != nil || p.Message == "" {
			return "", &StatusError{Status: res.StatusCode, Message: fmt.Sprintf("identity: %s: %s", req.URL.Path, res.Status)}
		}
		return "", &StatusError{Status: res.StatusCode, Message: "identity: " + p.Message, Code: p.Code}
	}
	for _, c := range res.Cookies() {
		if c.Name == protocol.SessionCookie {
			session = c.Value
		}
	}
	// A gateway may be newer than this program and answer with a field it does not know.
	return session, protojson.UnmarshalOptions{DiscardUnknown: true}.Unmarshal(answer, out)
}

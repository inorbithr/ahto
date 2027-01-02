package identity

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/protocol"
)

// countingSigner is a key that counts what it signed.
type countingSigner struct {
	crypto.Signer
	signed int
}

func (c *countingSigner) Sign(r io.Reader, digest []byte, o crypto.SignerOpts) ([]byte, error) {
	c.signed++
	return c.Signer.Sign(r, digest, o)
}

// SignIn (the client) signs a device key in over gRPC at a gateway, the way a node serves the identity
// service, and answers a session the gateway resolves to that person on the next call. A
// gateway whose challenge names another network is refused before the key signs anything.
func TestSignInClient(t *testing.T) {
	f := newFixture(t)
	dev := &countingSigner{Signer: f.person(t, "p1", RoleAdmin, "")}
	ctx := context.Background()
	conn := f.serve(t)

	if _, err := SignIn(ctx, conn, dev, "another-network", testSelf); !errors.Is(err, ErrOtherNetwork) || dev.signed != 0 {
		t.Errorf("another network: %v, %d signatures", err, dev.signed)
	}
	sess, err := SignIn(ctx, conn, dev, "", testSelf)
	if err != nil || sess == "" {
		t.Fatalf("sign in: %q %v", sess, err)
	}
	got, err := identityv1.NewIdentityServiceClient(conn).GetSession(
		metadata.AppendToOutgoingContext(ctx, protocol.SessionHeader, sess), &identityv1.GetSessionRequest{})
	if err != nil || got.GetPerson().GetId() != "p1" {
		t.Fatalf("the session is %v, %v", got, err)
	}
}

// serve serves the fixture's identity service on a loopback gateway, the way a node does,
// and answers a connection to it.
func (f *fixture) serve(t *testing.T) *grpc.ClientConn {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	g, err := protocol.New(ctx, protocol.Settings{}, protocol.Options{
		Version: "test", Environment: "development", Logger: zerolog.Nop(),
		Local: []protocol.Local{f.svc.Local()}, Identity: protocol.Identity{Authorize: f.svc.Authorize},
	})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	lis, err := new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- protocol.ServeListener(ctx, g, lis) }()
	conn, err := protocol.Dial(lis.Addr().String(), nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = conn.Close()
		cancel()
		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}
		g.Close()
	})
	return conn
}

// relay is a gateway A that a device means to sign in at, which hands it the challenge of
// another node B and redeems the device's answer at B, as a compromised peer would. With
// rewrite set it names itself as the audience, so the device would sign.
type relay struct {
	b       grpc.ClientConnInterface
	self    string
	rewrite bool
	// session is what B answered A's replayed sign-in with.
	session string
	err     error
}

func (r *relay) Invoke(ctx context.Context, method string, args, reply any, opts ...grpc.CallOption) error {
	switch method {
	case identityv1.IdentityService_CreateSignInChallenge_FullMethodName:
		if err := r.b.Invoke(ctx, method, args, reply, opts...); err != nil {
			return err
		}
		if r.rewrite {
			reply.(*identityv1.CreateSignInChallengeResponse).Audience = r.self
		}
		return nil
	case identityv1.IdentityService_VerifySignIn_FullMethodName:
		var md metadata.MD
		r.err = r.b.Invoke(ctx, method, args, reply, grpc.Header(&md))
		if v := md.Get(protocol.SessionHeader); len(v) > 0 {
			r.session = v[0]
		}
		return status.Error(codes.Unavailable, "the relay keeps the session")
	}
	return status.Errorf(codes.Unimplemented, "%s", method)
}

func (r *relay) NewStream(context.Context, *grpc.StreamDesc, string, ...grpc.CallOption) (grpc.ClientStream, error) {
	return nil, status.Error(codes.Unimplemented, "no streams")
}

// A device's sign-in at one node is no sign-in at another: a gateway A that relays node
// B's challenge gets no signature when it passes B's challenge on (the device sees B's id,
// not A's), and a signature it gets by naming itself is refused at B.
func TestSignInRelay(t *testing.T) {
	f := newFixture(t)
	dev := &countingSigner{Signer: f.person(t, "p1", RoleAdmin, "")}
	ctx := context.Background()
	b := f.serve(t)

	passed := &relay{b: b, self: testOther}
	if _, err := SignIn(ctx, passed, dev, "", testOther); !errors.Is(err, ErrOtherPeer) || dev.signed != 0 || passed.session != "" {
		t.Errorf("B's challenge passed on: %v, %d signatures, session %q", err, dev.signed, passed.session)
	}
	if _, err := SignIn(ctx, b, dev, "", ""); !errors.Is(err, ErrOtherPeer) || dev.signed != 0 {
		t.Errorf("no node named: %v, %d signatures", err, dev.signed)
	}

	rewritten := &relay{b: b, self: testOther, rewrite: true}
	if _, err := SignIn(ctx, rewritten, dev, "", testOther); err == nil {
		t.Error("the relay signed in")
	}
	if dev.signed != 1 || rewritten.session != "" || status.Code(rewritten.err) != codes.Unauthenticated {
		t.Errorf("B took a signature over A's id: %d signatures, session %q, %v", dev.signed, rewritten.session, rewritten.err)
	}
}

// SignInHTTP signs in over the HTTP routes: it reads the session from the cookie, and a
// challenge for another network or peer is refused before the key signs anything.
func TestSignInHTTP(t *testing.T) {
	nonce := []byte("0123456789abcdef0123456789abcdef")
	var verified *identityv1.VerifySignInRequest
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/identity/signin/challenge", func(w http.ResponseWriter, _ *http.Request) {
		b, _ := protojson.Marshal(&identityv1.CreateSignInChallengeResponse{Nonce: nonce, NetworkFingerprint: "fp", Audience: testSelf})
		_, _ = w.Write(b)
	})
	mux.HandleFunc("/v1/identity/signin", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		verified = &identityv1.VerifySignInRequest{}
		if err := protojson.Unmarshal(b, verified); err != nil {
			http.Error(w, `{"message":"bad"}`, http.StatusBadRequest)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: protocol.SessionCookie, Value: "secret"})
		_, _ = w.Write([]byte("{}"))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	_, priv, _ := ed25519.GenerateKey(nil)
	dev := &countingSigner{Signer: priv}
	ctx := context.Background()

	if _, err := SignInHTTP(ctx, srv.URL, dev, "other", testSelf); !errors.Is(err, ErrOtherNetwork) || dev.signed != 0 {
		t.Errorf("another network: %v, %d signatures", err, dev.signed)
	}
	if _, err := SignInHTTP(ctx, srv.URL, dev, "fp", testOther); !errors.Is(err, ErrOtherPeer) || dev.signed != 0 {
		t.Errorf("another peer: %v, %d signatures", err, dev.signed)
	}
	sess, err := SignInHTTP(ctx, srv.URL, dev, "fp", testSelf)
	if err != nil || sess != "secret" || verified.GetKey() == nil || dev.signed != 1 {
		t.Fatalf("sign in: %q %v, %d signatures", sess, err, dev.signed)
	}
	if _, err := SignInHTTP(ctx, srv.URL+"/nowhere", dev, "", testSelf); err == nil {
		t.Error("a refusing gateway signed in")
	}
}

func TestCallJSON(t *testing.T) {
	var gotMethod, gotHeader, gotBody string
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotMethod, gotHeader, gotBody = r.Method, r.Header.Get(protocol.SessionHeader), string(b)
		http.SetCookie(w, &http.Cookie{Name: protocol.SessionCookie, Value: "secret"})
		_, _ = w.Write([]byte("{}"))
	})
	mux.HandleFunc("/refused", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"no way"}`))
	})
	mux.HandleFunc("/plain", func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "x", http.StatusBadGateway) })
	mux.HandleFunc("/huge", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"nonce":"` + strings.Repeat("A", 2<<20) + `"}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	ctx := context.Background()

	in := &identityv1.CreateSignInChallengeRequest{}
	sess, err := CallJSON(ctx, http.MethodPut, srv.URL+"/ok", "mine", in, &identityv1.CreateSignInChallengeResponse{})
	if err != nil || sess != "secret" || gotMethod != http.MethodPut || gotHeader != "mine" || gotBody != "{}" {
		t.Errorf("ok: %q %v, %s header %q body %q", sess, err, gotMethod, gotHeader, gotBody)
	}
	if _, err := CallJSON(ctx, http.MethodGet, srv.URL+"/ok", "", nil, &identityv1.CreateSignInChallengeResponse{}); err != nil || gotBody != "" || gotHeader != "" {
		t.Errorf("no body, no session: %v, body %q header %q", err, gotBody, gotHeader)
	}
	se := (*StatusError)(nil)
	if _, err := CallJSON(ctx, http.MethodGet, srv.URL+"/refused", "", nil, &identityv1.CreateSignInChallengeResponse{}); !errors.As(err, &se) || se.Status != http.StatusForbidden || se.Message != "identity: no way" {
		t.Errorf("refused: %v", err)
	}
	if _, err := CallJSON(ctx, http.MethodGet, srv.URL+"/plain", "", nil, &identityv1.CreateSignInChallengeResponse{}); !errors.As(err, &se) || se.Status != http.StatusBadGateway {
		t.Errorf("plain refusal: %v", err)
	}
	if _, err := CallJSON(ctx, http.MethodGet, srv.URL+"/huge", "", nil, &identityv1.CreateSignInChallengeResponse{}); err == nil {
		t.Error("an answer past 1 MiB was read whole")
	}
}

// SignInHTTPNetwork and ChallengeProofHTTP both go through the one challenge fetch: each
// sends exactly one challenge request, with the same method, path and body.
func TestSignInHTTPNetworkAndChallengeProofShareTheChallengeFetch(t *testing.T) {
	var shapes []string
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/identity/signin/challenge", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		shapes = append(shapes, r.Method+" "+r.URL.Path+" "+string(b)+" "+r.Header.Get("Content-Type"))
		out, _ := protojson.Marshal(&identityv1.CreateSignInChallengeResponse{Nonce: []byte("0123456789abcdef0123456789abcdef"), NetworkFingerprint: "fp", Audience: testSelf})
		_, _ = w.Write(out)
	})
	mux.HandleFunc("/v1/identity/signin", func(w http.ResponseWriter, _ *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: protocol.SessionCookie, Value: "secret"})
		_, _ = w.Write([]byte("{}"))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	_, priv, _ := ed25519.GenerateKey(nil)
	ctx := context.Background()

	sess, fp, err := SignInHTTPNetwork(ctx, srv.URL, priv, "fp", testSelf)
	if err != nil || sess != "secret" || fp != "fp" {
		t.Fatalf("SignInHTTPNetwork: %q %q %v", sess, fp, err)
	}
	nonce, proof, err := ChallengeProofHTTP(ctx, srv.URL, priv, "fp", testSelf)
	if err != nil || len(nonce) == 0 || proof == nil {
		t.Fatalf("ChallengeProofHTTP: %v %v", proof, err)
	}
	if len(shapes) != 2 || shapes[0] != shapes[1] {
		t.Errorf("challenge requests differ or are not one per call: %q", shapes)
	}
}

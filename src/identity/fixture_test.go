package identity

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"github.com/inorbithr/ahto/src/buildhealth"
	"net"
	"sync"
	"testing"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/p2p/authority"
	"github.com/inorbithr/ahto/src/p2p/p2ptest"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/rs/zerolog"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/test/bufconn"
)

// fixture is a network log with an admin key, the identity service over it, and a gRPC
// client reaching that service the way the gateway does.
type fixture struct {
	log    *p2p.LogV2
	admin  *ecdsa.PrivateKey
	dir    string
	svc    *Service
	client identityv1.IdentityServiceClient
	clock  time.Time
	logger zerolog.Logger     // the gateway's; the zero value writes nothing
	builds buildhealth.Log    // the build record the gateway answers
	ca     ed25519.PrivateKey // the network CA key, for the entries only it signs
	mu     sync.RWMutex       // guards clock for setClock
}

// nowLocked is the service clock: f.clock, read under a lock so a test may move it while the service's own
// sweep runs (setClock).
func (f *fixture) nowLocked() time.Time {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.clock
}

// setClock moves the clock the service reads.
func (f *fixture) setClock(t time.Time) {
	f.mu.Lock()
	f.clock = t
	f.mu.Unlock()
}

func newFixture(t testing.TB) *fixture { return newFixtureAt(t, time.Unix(1_800_000_000, 0)) }

// newFixtureAt is newFixture with the network founded, and the service clock set, at clock.
func newFixtureAt(t testing.TB, clock time.Time) *fixture {
	t.Helper()
	_, ca, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{log: p2p.NewLogV2("acme", nil), admin: admin, clock: clock, ca: ca}
	_, gpub := p2ptest.Guardians(4)
	if err := authority.Found(f.log, authority.Founding{CA: ca, Guardians: gpub, K: 3, Admin: admin, Time: f.clock}); err != nil {
		t.Fatal(err)
	}
	f.dir = t.TempDir()
	f.boot(t)
	return f
}

// boot starts the identity service on the fixture's folder, as a node start does, and
// points the client at it.
func (f *fixture) boot(t testing.TB) {
	t.Helper()
	svc, err := New(f.dir, f.log, &testLease{serving: true})
	if err != nil {
		t.Fatal(err)
	}
	svc.setNow(f.nowLocked)
	svc.Origins = []string{origin}
	svc.Self = testSelf
	t.Cleanup(func() { _ = svc.Close() })
	f.svc = svc

	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	identityv1.RegisterIdentityServiceServer(srv, svc)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	conn, err := grpc.NewClient("passthrough:///identity", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	f.client = identityv1.NewIdentityServiceClient(conn)
}

func (f *fixture) add(t testing.TB, key crypto.Signer, d p2p.Draft) {
	t.Helper()
	if _, err := f.log.Add(key, d); err != nil {
		t.Fatal(err)
	}
}

// person adds a person with roles and a fresh device key, and returns that key.
func (f *fixture) person(t testing.TB, id string, roles p2p.RoleSet, glob string) crypto.Signer {
	t.Helper()
	_, dev, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f.personWith(t, id, dev, roles, glob)
	return dev
}

// personWith adds the person id with dev as its one credential.
func (f *fixture) personWith(t testing.TB, id string, dev crypto.Signer, roles p2p.RoleSet, glob string) {
	t.Helper()
	key, err := p2p.KeyV2(dev)
	if err != nil {
		t.Fatal(err)
	}
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindPerson, F: [][]byte{[]byte(id), []byte(id)}})
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindCredential, F: [][]byte{[]byte(id), key, nil, nil}})
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindGrant, Arg: uint64(roles), F: [][]byte{[]byte(id), []byte(glob)}})
}

// ctx is a call from origin, carrying the session the gateway resolved, if any.
func ctx(origin, session string) context.Context {
	kv := []string{protocol.MDOrigin, origin, protocol.MDClient, "test"}
	if session != "" {
		kv = append(kv, protocol.MDSession, session)
	}
	return metadata.NewOutgoingContext(context.Background(), metadata.Pairs(kv...))
}

// signIn asks for a challenge from origin and answers it with dev. It returns the
// response, the session secret the header carried, and the error.
func (f *fixture) signIn(c context.Context, dev crypto.Signer, origin string) (*identityv1.VerifySignInResponse, string, error) {
	ch, err := f.client.CreateSignInChallenge(c, &identityv1.CreateSignInChallengeRequest{})
	if err != nil {
		return nil, "", err
	}
	return f.answer(c, dev, ch.GetNonce(), ch.GetNetworkFingerprint(), origin)
}

func (f *fixture) answer(c context.Context, dev crypto.Signer, nonce []byte, fp, origin string) (*identityv1.VerifySignInResponse, string, error) {
	key, _ := p2p.KeyV2(dev)
	digest := sha256.Sum256(SignText(fp, nonce, origin, f.svc.Self))
	sig, err := dev.Sign(rand.Reader, digest[:], crypto.Hash(0))
	if err != nil {
		return nil, "", err
	}
	var hdr metadata.MD
	resp, err := f.client.VerifySignIn(c, &identityv1.VerifySignInRequest{
		Nonce: nonce,
		Proof: &identityv1.VerifySignInRequest_Key{Key: &identityv1.KeySignature{CredentialId: hexKey(key), Signature: sig}},
	}, grpc.Header(&hdr))
	return resp, setSession(hdr), err
}

// setSession is the session secret a response header sets, or "".
func setSession(hdr metadata.MD) string {
	if v := hdr.Get(protocol.MDSetSession); len(v) > 0 {
		return v[0]
	}
	return ""
}

// testLease is a lease that serves or not, as a test sets it.
type testLease struct {
	serving  bool
	nonVoter bool // not in authority.voters
	status   authority.Status
}

func (l *testLease) Voter() bool              { return !l.nonVoter }
func (l *testLease) Serving() bool            { return l.serving }
func (l *testLease) Status() authority.Status { return l.status }

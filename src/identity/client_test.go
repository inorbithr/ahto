package identity

import (
	"context"
	"crypto"
	"errors"
	"io"
	"net"
	"testing"

	"github.com/rs/zerolog"
	"google.golang.org/grpc/metadata"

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
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	g, err := protocol.New(ctx, protocol.Settings{}, protocol.Options{
		Version: "test", Environment: "development", Logger: zerolog.Nop(),
		Local: []protocol.Local{f.svc.Local()}, Authorize: f.svc.Authorize,
	})
	if err != nil {
		t.Fatal(err)
	}
	lis, err := new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- protocol.ServeListener(ctx, g, lis) }()
	conn, err := protocol.Dial(lis.Addr().String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = conn.Close()
		cancel()
		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}
		g.Close()
	}()

	if _, err := SignIn(ctx, conn, dev, "another-network"); !errors.Is(err, ErrOtherNetwork) || dev.signed != 0 {
		t.Errorf("another network: %v, %d signatures", err, dev.signed)
	}
	sess, err := SignIn(ctx, conn, dev, "")
	if err != nil || sess == "" {
		t.Fatalf("sign in: %q %v", sess, err)
	}
	got, err := identityv1.NewIdentityServiceClient(conn).GetSession(
		metadata.AppendToOutgoingContext(ctx, protocol.SessionHeader, sess), &identityv1.GetSessionRequest{})
	if err != nil || got.GetPerson().GetId() != "p1" {
		t.Fatalf("the session is %v, %v", got, err)
	}
}

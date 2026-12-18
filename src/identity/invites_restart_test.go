package identity

import (
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// A restart opens the service before the membership log is read. An invite record kept on disk
// must neither crash New (a nil snapshot) nor be dropped as one the log never got.
func TestNewWithInviteRecordsBeforeTheLogIsRead(t *testing.T) {
	dir := t.TempDir()
	id := strings.Repeat("ab", 32)
	rec := `{"` + id + `":{"name":"Ana","at":1}}`
	if err := os.WriteFile(filepath.Join(dir, inviteMetaFile), []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := New(dir, p2p.NewLogV2("acme", nil), &testLease{serving: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	if got := svc.invites.get(id); got.Name != "Ana" {
		t.Errorf("the record was pruned before the log was read: %+v", got)
	}
}

// Peeking at an invite before the log is read answers the same refusal as an unknown invite,
// signed out, on a public node and a private one.
func TestPeekInviteBeforeTheLogIsRead(t *testing.T) {
	svc, err := New(t.TempDir(), p2p.NewLogV2("acme", nil), &testLease{serving: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	token := base64.RawURLEncoding.EncodeToString(b)
	for _, public := range []bool{false, true} {
		svc.Public = public
		_, err := svc.PeekInvite(ctx("https://ahto.example", ""), &identityv1.PeekInviteRequest{Token: token})
		if status.Code(err) != codes.NotFound {
			t.Errorf("public=%v: %v, want NotFound", public, err)
		}
	}
}

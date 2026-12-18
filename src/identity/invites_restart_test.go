package identity

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/p2p"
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

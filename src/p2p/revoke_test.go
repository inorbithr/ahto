package p2p

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/protocol"
)

func revokeServer(t *testing.T, dir string, admitted *int) (*Server, Settings) {
	t.Helper()
	s := testSettings(t, ModeServer)
	s.Dir = dir
	keyFor(t, s)
	nd := start(t, s, Network{ID: "acme"})
	return NewServer([]*Node{nd}, nil).WithOps(Ops{
		RevokedPath: func(id string) string { return s.RevokedPath(Network{ID: id}) },
		Admit: func(context.Context, *p2pv1.AdmitMemberRequest) (*p2pv1.AdmitMemberResponse, error) {
			*admitted++
			return &p2pv1.AdmitMemberResponse{}, nil
		},
	}), s
}

func TestRevokeInviteStopsAdmitAndSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	admitted := 0
	srv, s := revokeServer(t, dir, &admitted)
	ctx := context.Background()
	id, other := NewInviteID(), NewInviteID()
	admit := func(srv *Server, inv string) error {
		_, err := srv.AdmitMember(ctx, &p2pv1.AdmitMemberRequest{Network: "acme", PeerId: randomID(t).String(), InviteId: inv})
		return err
	}
	if _, err := srv.RevokeInvite(ctx, &p2pv1.RevokeInviteRequest{Network: "acme", InviteId: id}); err != nil {
		t.Fatal(err)
	}
	if err := admit(srv, id); status.Code(err) != codes.FailedPrecondition || protocol.Reason(err) != ReasonInviteRevoked {
		t.Fatalf("a revoked id: %v", err)
	}
	if err := admit(srv, other); err != nil {
		t.Fatalf("another id: %v", err)
	}
	if err := admit(srv, ""); err != nil {
		t.Fatalf("no id: %v", err)
	}
	if admitted != 2 {
		t.Fatalf("Admit ran %d times, want 2", admitted)
	}
	// A restart: a new server over the same directory reads the file.
	srv2, _ := revokeServer(t, dir, &admitted)
	if err := admit(srv2, id); protocol.Reason(err) != ReasonInviteRevoked {
		t.Fatalf("after a restart: %v", err)
	}
	b, err := os.ReadFile(s.RevokedPath(Network{ID: "acme"}))
	if err != nil || len(b) != len(id)+1+10+1 {
		t.Fatalf("the file holds ids and expiry only: %q %v", b, err)
	}
}

func TestRevokeInviteErrors(t *testing.T) {
	admitted := 0
	srv, _ := revokeServer(t, t.TempDir(), &admitted)
	ctx := context.Background()
	_, err := srv.RevokeInvite(ctx, &p2pv1.RevokeInviteRequest{Network: "acme", InviteId: "not-an-id"})
	if status.Code(err) != codes.InvalidArgument || protocol.Reason(err) != ReasonInviteUnknown {
		t.Fatalf("a malformed id: %v", err)
	}
	if _, err := srv.RevokeInvite(ctx, &p2pv1.RevokeInviteRequest{Network: "nope", InviteId: NewInviteID()}); status.Code(err) != codes.NotFound {
		t.Fatalf("an unknown network: %v", err)
	}
	// A well-formed id this node never issued is recorded and answers OK; the expiry is capped.
	res, err := srv.RevokeInvite(ctx, &p2pv1.RevokeInviteRequest{Network: "acme", InviteId: NewInviteID(), Expires: timestamppb.New(time.Now().Add(1000 * time.Hour))})
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Until(res.Until.AsTime()); d > RevokedTTL || d < RevokedTTL-time.Minute {
		t.Fatalf("until is %v away, want about %v", d, RevokedTTL)
	}
}

func TestRevokedCapAndExpiry(t *testing.T) {
	dir := t.TempDir()
	path := func(n string) string { return filepath.Join(dir, n+".revoked") }
	now := time.Now()
	full := map[string]int64{}
	for len(full) < MaxRevoked {
		full[NewInviteID()] = now.Add(time.Hour).Unix()
	}
	if err := writeRevoked(path("acme"), full); err != nil {
		t.Fatal(err)
	}
	r := NewRevoked(path)
	if _, err := r.Add("acme", NewInviteID(), time.Time{}, now); !errors.Is(err, ErrRevokedFull) {
		t.Fatalf("the 4097th: %v", err)
	}
	var one, two string
	for k := range full {
		one, two = k, one
	}
	if _, err := r.Add("acme", one, time.Time{}, now); err != nil {
		t.Fatalf("an id already held: %v", err)
	}
	// Past their expiry the entries are dropped on the next revoke and do not count.
	later := now.Add(2 * time.Hour)
	if has, _ := r.Has("acme", two, func() time.Time { return later }); has {
		t.Fatal("an expired entry still counts")
	}
	if _, err := r.Add("acme", NewInviteID(), time.Time{}, later); err != nil {
		t.Fatalf("after the entries expired: %v", err)
	}
	b, _ := os.ReadFile(path("acme"))
	if n := len(b) / (inviteIDLen + 12); n > 2 {
		t.Fatalf("the file holds %d entries after the sweep", n)
	}
}

// BenchmarkRevokedHas is the check AdmitMember makes for an invite id: a hit and a miss.
func BenchmarkRevokedHas(b *testing.B) {
	dir := b.TempDir()
	r := NewRevoked(func(n string) string { return filepath.Join(dir, n+".revoked") })
	ids := make([]string, 64)
	for i := range ids {
		ids[i] = NewInviteID()
		if _, err := r.Add("acme", ids[i], time.Time{}, time.Now()); err != nil {
			b.Fatal(err)
		}
	}
	miss := NewInviteID()
	b.Run("hit", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; b.Loop(); i++ {
			if ok, _ := r.Has("acme", ids[i&63], time.Now); !ok {
				b.Fatal("miss")
			}
		}
	})
	b.Run("miss", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if ok, _ := r.Has("acme", miss, time.Now); ok {
				b.Fatal("hit")
			}
		}
	})
}

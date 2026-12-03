package identity

import (
	"testing"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p/authority"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// GetAuthorityStatus is the lease's status in the proto's terms: the states in order,
// times to the second, the outage policy by its duration; OFF without a log.
func TestAuthorityStatus(t *testing.T) {
	f := newFixture(t)
	at := time.Unix(1_800_000_000, 123_456_789)
	f.svc.lease.(*testLease).status = authority.Status{
		State: authority.StateServingLastVerified, LeaseEnd: at, LastVerified: at.Add(-time.Minute),
		ServeUntil: at.Add(time.Hour), Epoch: 7, Seq: 42, Head: [32]byte{1}, Outage: time.Hour,
	}
	got, err := f.client.GetAuthorityStatus(ctx(origin, ""), &identityv1.GetAuthorityStatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	sec := func(t time.Time) *timestamppb.Timestamp { return timestamppb.New(time.Unix(t.Unix(), 0)) }
	want := &identityv1.GetAuthorityStatusResponse{
		LeaseState:     identityv1.GetAuthorityStatusResponse_LEASE_STATE_SERVING_LAST_VERIFIED,
		LeaseExpiresAt: sec(at), LastVerifiedAt: sec(at.Add(-time.Minute)), ServeLastVerifiedUntil: sec(at.Add(time.Hour)),
		Epoch: 7, HeadSeq: 42, HeadHash: append([]byte{1}, make([]byte, 31)...),
		Outage: identityv1.OutagePolicy_OUTAGE_POLICY_SERVE_LAST_VERIFIED,
	}
	if !proto.Equal(got, want) {
		t.Errorf("status:\n got %v\nwant %v", got, want)
	}

	f.svc.lease.(*testLease).status = authority.Status{State: authority.StateLeased}
	if got := f.svc.AuthorityStatus(); got.GetOutage() != identityv1.OutagePolicy_OUTAGE_POLICY_FAIL_CLOSED ||
		got.GetLeaseState() != identityv1.GetAuthorityStatusResponse_LEASE_STATE_OK || got.GetCertificateNotAfter() != nil {
		t.Errorf("leased, fail closed: %v", got)
	}

	// A node outside authority.voters never holds a lease: NOT_VOTER, not RECONNECTING.
	f.svc.lease.(*testLease).nonVoter = true
	f.svc.lease.(*testLease).status = authority.Status{State: authority.StateReconnecting}
	if got := f.svc.AuthorityStatus().GetLeaseState(); got != identityv1.GetAuthorityStatusResponse_LEASE_STATE_NOT_VOTER {
		t.Errorf("non-voter: %v", got)
	}
	f.svc.lease.(*testLease).nonVoter = false

	off, err := New("", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := off.AuthorityStatus().GetLeaseState(); got != identityv1.GetAuthorityStatusResponse_LEASE_STATE_OFF {
		t.Errorf("off: %v", got)
	}
}

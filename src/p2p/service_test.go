package p2p

import (
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

// With p2p off the service lists no networks, and a network it does not run is NOT_FOUND,
// an empty one INVALID_ARGUMENT, for GetSelf and ListPeers alike.
func TestServerWithoutNetworks(t *testing.T) {
	s := NewServer(nil, nil)
	res, err := s.ListNetworks(t.Context(), &p2pv1.ListNetworksRequest{})
	if err != nil || len(res.GetNetworks()) != 0 {
		t.Fatalf("list networks: %v %v", res, err)
	}
	for _, c := range []struct {
		network string
		want    codes.Code
	}{{"", codes.InvalidArgument}, {"acme", codes.NotFound}} {
		_, err := s.GetSelf(t.Context(), &p2pv1.GetSelfRequest{Network: c.network})
		if status.Code(err) != c.want {
			t.Errorf("GetSelf(%q): %v, want %s", c.network, err, c.want)
		}
		_, err = s.ListPeers(t.Context(), &p2pv1.ListPeersRequest{Network: c.network})
		if status.Code(err) != c.want {
			t.Errorf("ListPeers(%q): %v, want %s", c.network, err, c.want)
		}
	}
}

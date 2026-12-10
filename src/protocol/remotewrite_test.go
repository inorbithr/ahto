package protocol

import (
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// TestRemoteWriteRule is the truth table of the write rule for a gateway open to the
// network (atlas/adr/0071): with sign-in off and no write token, a write needs the caller
// to be on this machine or its socket peer to be in trusted_proxies. Nothing changes on a
// loopback bind, with sign-in on, with the write token, for a read or for a self-call.
func TestRemoteWriteRule(t *testing.T) {
	ctx := t.Context()
	auth := func(*Caller, *transcode.Rpc, proto.Message) (string, error) { return "", nil }
	const token = "s3cret-write-token"
	remote := Settings{AllowRemote: true, Listen: "0.0.0.0:8080", TrustedProxies: AddressList{"192.0.2.0/24", "2001:db8::1"}}
	cases := []struct {
		name   string
		set    Settings
		opts   Options
		caller *Caller
		peer   string
		rpc    string
		refuse bool
	}{
		{"remote write refused", remote, Options{}, &Caller{}, "198.51.100.5:1", "echo_say", true},
		{"forged loopback origin does not count", remote, Options{}, &Caller{Origin: "http://localhost:3000"}, "198.51.100.5:1", "echo_say", true},
		{"empty host binds every address", Settings{AllowRemote: true, Listen: ":8080"}, Options{}, &Caller{}, "", "echo_say", true},
		{"loopback caller passes", remote, Options{}, &Caller{Loopback: true}, "127.0.0.1:1", "echo_say", false},
		{"self-call passes", remote, Options{}, nil, "", "echo_say", false},
		{"read passes", remote, Options{}, &Caller{}, "198.51.100.5:1", "find_find", false},
		{"signed-in gateway passes", remote, Options{Authorize: auth}, &Caller{}, "198.51.100.5:1", "echo_say", false},
		{"loopback bind passes", Settings{AllowRemote: true, Listen: "127.0.0.1:8080"}, Options{}, &Caller{}, "198.51.100.5:1", "echo_say", false},
		{"trusted peer passes", remote, Options{}, &Caller{Trusted: true}, "192.0.2.9:1", "echo_say", false},
		{"write token decides alone: missing", Settings{AllowRemote: true, Listen: "0.0.0.0:8080", WriteToken: token}, Options{}, &Caller{Loopback: true}, "", "echo_say", true},
		{"write token decides alone: sent", Settings{AllowRemote: true, Listen: "0.0.0.0:8080", WriteToken: token}, Options{}, &Caller{WriteToken: token}, "", "echo_say", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.opts.Logger, tc.opts.Local = zerolog.Nop(), []Local{echo(t, "echo"), find(t)}
			g, err := New(ctx, tc.set, tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			defer g.Close()
			rpc, ok := g.Lookup(tc.rpc)
			if !ok {
				t.Fatal(tc.rpc, "not found")
			}
			in := ctx
			if tc.caller != nil {
				in = WithCaller(ctx, tc.caller)
			}
			s, err := g.Invoke(in, "rest", rpc, proto.Message(dynamicpb.NewMessage(rpc.Method.Input())))
			if s != nil {
				s.Close()
			}
			if got := status.Code(err) == codes.PermissionDenied; got != tc.refuse {
				t.Errorf("refused %v, want %v (%v)", got, tc.refuse, err)
			}
			if want := map[bool]string{true: ReasonWriteToken, false: ReasonRemoteWrite}[tc.set.WriteToken != ""]; tc.refuse && reasonOf(err) != want {
				t.Errorf("refusal reason %q, want %q", reasonOf(err), want)
			}
			if tc.refuse && tc.set.WriteToken == "" && !strings.Contains(err.Error(), "sign-in") {
				t.Errorf("the refusal does not name the fix: %v", err)
			}
		})
	}
}

// trusted_proxies matches the socket peer only, by address or range, IPv4-mapped included;
// it is off when empty, and a bad entry fails validation.
func TestTrustedPeer(t *testing.T) {
	on := &Gateway{}
	on.trusted, _ = ParseTrustedProxies(AddressList{"192.0.2.0/24", " 2001:db8::1 ", "172.17.0.1"})
	off := &Gateway{}
	for peer, want := range map[string]bool{
		"192.0.2.9:1": true, "[2001:db8::1]:1": true, "172.17.0.1:80": true, "[::ffff:172.17.0.1]:80": true, "172.17.0.2:80": false,
		"192.0.3.1:1": false, "localhost:1": false, "": false, "not an address": false,
	} {
		if got := on.trustedPeer(peer); got != want {
			t.Errorf("trustedPeer(%q) = %v, want %v", peer, got, want)
		}
		if off.trustedPeer(peer) {
			t.Errorf("an empty trusted_proxies trusted %q", peer)
		}
	}
	for _, bad := range []AddressList{{"proxy.example"}, {"10.0.0.0/33"}, {"1.2.3"}, {"0.0.0.0/0"}, {"::/0"}, {"192.0.2.1", "0.0.0.0/0"}} {
		s := Settings{AllowRemote: true, Listen: "0.0.0.0:8080", TrustedProxies: bad}
		s.SetDefaults()
		if err := s.Validate(); err == nil {
			t.Errorf("trusted_proxies %v passed validation", bad)
		}
	}
}

// A prefix with no bits is refused by name; an entry wider than /8 (IPv4) or /32 (IPv6) that is not a
// private or loopback range is warned about at start, and the warning reaches the gateway log.
func TestTrustedProxiesWide(t *testing.T) {
	for _, e := range []string{"0.0.0.0/0", "::/0", "0.0.0.0/0 "} {
		_, err := ParseTrustedProxies(AddressList{e})
		if err == nil || !strings.Contains(err.Error(), "matches every address") {
			t.Errorf("%q: error %v", e, err)
		}
	}
	for list, want := range map[string]int{
		"8.0.0.0/7": 1, "128.0.0.0/1": 1, "2000::/3": 1, "2001::/16": 1, // wide and public
		"10.0.0.0/8": 0, "172.16.0.0/12": 0, "192.168.0.0/16": 0, "127.0.0.1": 0, "fc00::/7": 0, "fe80::/10": 0, "::1": 0, // private
		"8.8.0.0/16": 0, "2001:db8::/32": 0, "192.0.2.0/24": 0, // public but narrow enough
		"172.0.0.0/8": 0, "1.0.0.0/8": 0,
	} {
		ps, err := ParseTrustedProxies(AddressList{list})
		if err != nil {
			t.Fatal(list, err)
		}
		if got := len(WideTrustedProxies(ps)); got != want {
			t.Errorf("%s: %d warnings, want %d", list, got, want)
		}
	}
	var buf strings.Builder
	g, err := New(t.Context(), Settings{AllowRemote: true, Listen: "0.0.0.0:8080", TrustedProxies: AddressList{"8.0.0.0/7", "10.0.0.0/8"}},
		Options{Logger: zerolog.New(&buf), Local: []Local{echo(t, "echo")}})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	if !strings.Contains(buf.String(), "8.0.0.0/7") || strings.Contains(buf.String(), "10.0.0.0/8") || !strings.Contains(buf.String(), `"level":"warn"`) {
		t.Errorf("start log: %s", buf.String())
	}
}

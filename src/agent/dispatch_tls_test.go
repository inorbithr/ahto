package agent

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/internal/testcert"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/protobuf/types/known/emptypb"
)

// testCA makes a CA, writes its certificate as a PEM file named name in dir, and returns
// the file with a function that makes a server certificate for the given IP under that CA.
func testCA(t *testing.T, dir, name string) (caFile string, sign func(ip string) tls.Certificate) {
	t.Helper()
	ca := testcert.NewCA(t, nil, testcert.Options{CommonName: name})
	return ca.WriteCert(t, dir, name), func(ip string) tls.Certificate {
		return testcert.Leaf(t, ca, testcert.Options{
			CommonName: "peer", KeyUsage: x509.KeyUsageDigitalSignature,
			ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPs: []net.IP{net.ParseIP(ip)},
		}).TLS()
	}
}

// TestDialPeerTLS: dialPeer trusts the peer's certificate only when it chains to the CA in
// ca_file and names the host dialled. A certificate signed by another CA is refused, so is
// one for another host name, and so is any certificate when no ca_file is set (the system
// roots do not hold the test CA).
func TestDialPeerTLS(t *testing.T) {
	dir := t.TempDir()
	goodCA, sign := testCA(t, dir, "good-ca")
	rogueCA, _ := testCA(t, dir, "rogue-ca")

	// serve starts a TLS server on loopback whose certificate names ip.
	serve := func(ip string) string {
		lis, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		srv := grpc.NewServer(grpc.Creds(credentials.NewTLS(&tls.Config{Certificates: []tls.Certificate{sign(ip)}, MinVersion: tls.VersionTLS12})))
		go func() { _ = srv.Serve(lis) }()
		t.Cleanup(srv.Stop)
		return "https://" + lis.Addr().String()
	}
	url := serve("127.0.0.1")
	otherHost := serve("192.0.2.1") // a documentation address: the certificate names a host we do not dial

	// call invokes a method the server does not have: Unimplemented when the TLS
	// handshake passed, Unavailable when it failed.
	call := func(p DispatchPeer) error {
		conn, closeFn, err := dialPeer(context.Background(), p)
		if err != nil {
			return err
		}
		defer func() { _ = closeFn() }()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return conn.Invoke(ctx, "/ahto.test.v1.Probe/Ping", &emptypb.Empty{}, &emptypb.Empty{})
	}

	if got := code(call(DispatchPeer{URL: url, CAFile: goodCA})); got != codes.Unimplemented {
		t.Errorf("the right CA: %v, want Unimplemented (handshake passed)", got)
	}
	for name, p := range map[string]DispatchPeer{
		"a certificate from another CA": {URL: url, CAFile: rogueCA},
		"no ca_file":                    {URL: url},
		"a wrong host name":             {URL: otherHost, CAFile: goodCA},
	} {
		err := call(p)
		if got := code(err); got != codes.Unavailable || !strings.Contains(err.Error(), "failed to verify certificate: x509:") {
			t.Errorf("%s: %v, want Unavailable with a certificate verification error", name, err)
		}
	}
}

// TestDialPeerRefusesPlainHTTPToARemoteHost: dialPeer never opens a plain gRPC connection
// to a host that is not this machine; it fails before it dials.
func TestDialPeerRefusesPlainHTTPToARemoteHost(t *testing.T) {
	for _, raw := range []string{"http://peer.example.com:9090", "http://10.0.0.1:9090", "http://127.0.0.1.example.com"} {
		conn, _, err := dialPeer(context.Background(), DispatchPeer{URL: raw})
		if err == nil || !strings.Contains(err.Error(), "loopback") {
			t.Errorf("%s: error = %v, want a refusal naming loopback", raw, err)
		}
		if conn != nil {
			t.Errorf("%s: dialled anyway", raw)
		}
	}
}

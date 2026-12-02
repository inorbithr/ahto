package agent

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/protobuf/types/known/emptypb"
)

// testCA makes a CA, writes its certificate as a PEM file named name in dir, and returns
// the file with a function that makes a server certificate for the given IP under that CA.
func testCA(t *testing.T, dir, name string) (caFile string, sign func(ip string) tls.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageCertSign, IsCA: true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	caFile = filepath.Join(dir, name)
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return caFile, func(ip string) tls.Certificate {
		leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		leaf := &x509.Certificate{
			SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "peer"},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
			KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			IPAddresses: []net.IP{net.ParseIP(ip)},
		}
		ld, err := x509.CreateCertificate(rand.Reader, leaf, ca, &leafKey.PublicKey, key)
		if err != nil {
			t.Fatal(err)
		}
		return tls.Certificate{Certificate: [][]byte{ld}, PrivateKey: leafKey}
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

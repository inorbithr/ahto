package testcert

import (
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"net"
	"os"
	"testing"
	"time"
)

func TestChainAndFiles(t *testing.T) {
	root := NewCA(t, nil, Options{CommonName: "root"})
	inter := NewCA(t, root, Options{CommonName: "inter"})
	ext := pkix.Extension{Id: []int{1, 3, 6, 1, 4, 1, 45724, 1, 1, 4}, Value: []byte{4, 1, 7}}
	leaf := Leaf(t, inter, Options{
		IPs: []net.IP{net.ParseIP("127.0.0.1")}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		Extensions: []pkix.Extension{ext}, Mutate: func(c *x509.Certificate) { c.DNSNames = []string{"mut.test"} },
	})
	inters := x509.NewCertPool()
	inters.AddCert(inter.Certificate)
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: root.Pool(), Intermediates: inters, DNSName: "mut.test"}); err != nil {
		t.Fatalf("leaf does not chain to the root: %v", err)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: NewCA(t, nil, Options{}).Pool(), Intermediates: inters}); err == nil {
		t.Error("leaf chained to an unrelated CA")
	}
	found := false
	for _, e := range leaf.Extensions {
		found = found || e.Id.Equal(ext.Id)
	}
	if !found {
		t.Error("extra extension missing")
	}

	dir := t.TempDir()
	certFile, keyFile := leaf.WriteFiles(t, dir, "leaf")
	if _, err := tls.LoadX509KeyPair(certFile, keyFile); err != nil {
		t.Errorf("written files do not load: %v", err)
	}
	if b, err := os.ReadFile(root.WriteCert(t, dir, "root.pem")); err != nil || string(b) != string(root.CertPEM()) {
		t.Errorf("WriteCert: %v", err)
	}
}

func TestValidityAndSelfSigned(t *testing.T) {
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	c := Leaf(t, nil, Options{Now: now, Validity: 24 * time.Hour})
	if !c.NotBefore.Equal(now.Add(-time.Hour)) || !c.NotAfter.Equal(now.Add(24*time.Hour)) {
		t.Errorf("validity %v to %v", c.NotBefore, c.NotAfter)
	}
	if c.IsCA {
		t.Error("Leaf made a CA")
	}
	if !NewCA(t, nil, Options{}).IsCA {
		t.Error("NewCA did not make a CA")
	}
}

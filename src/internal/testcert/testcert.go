// Package testcert makes throwaway certificates for tests: a CA, a leaf it signs, and the
// PEM files and TLS values the tests hand to the code under test. Every key is a fresh P-256
// key. Use it from _test.go files only; nothing in a shipped binary may import it.
package testcert

import (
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
	"sync/atomic"
	"testing"
	"time"
)

// Cert is an issued certificate with its key.
type Cert struct {
	*x509.Certificate
	Key *ecdsa.PrivateKey
}

// Options shape a certificate. The zero value is a certificate named "test" that is valid
// from an hour ago to an hour ahead.
type Options struct {
	CommonName  string        // the subject's common name; "test" when empty
	Subject     *pkix.Name    // the whole subject, in place of CommonName
	Now         time.Time     // the validity starts an hour before it; time.Now() when zero
	Validity    time.Duration // how long after Now it stays valid; one hour when zero
	KeyUsage    x509.KeyUsage // for a CA, x509.KeyUsageCertSign when zero
	ExtKeyUsage []x509.ExtKeyUsage
	IPs         []net.IP
	DNSNames    []string
	Extensions  []pkix.Extension        // extra extensions, for example an attestation AAGUID
	Mutate      func(*x509.Certificate) // last word on the template, before it is signed
}

var serial atomic.Int64

// NewCA makes a certificate authority signed by parent, or by itself when parent is nil.
func NewCA(t testing.TB, parent *Cert, o Options) *Cert {
	t.Helper()
	if o.KeyUsage == 0 {
		o.KeyUsage = x509.KeyUsageCertSign
	}
	return issue(t, parent, o, true)
}

// Leaf makes a certificate that is not a CA, signed by parent, or by itself when parent is nil.
func Leaf(t testing.TB, parent *Cert, o Options) *Cert {
	t.Helper()
	return issue(t, parent, o, false)
}

func issue(t testing.TB, parent *Cert, o Options, ca bool) *Cert {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now, validity := o.Now, o.Validity
	if now.IsZero() {
		now = time.Now()
	}
	if validity == 0 {
		validity = time.Hour
	}
	subject := pkix.Name{CommonName: "test"}
	if o.CommonName != "" {
		subject.CommonName = o.CommonName
	}
	if o.Subject != nil {
		subject = *o.Subject
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial.Add(1)), Subject: subject,
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(validity),
		KeyUsage: o.KeyUsage, ExtKeyUsage: o.ExtKeyUsage, IPAddresses: o.IPs, DNSNames: o.DNSNames,
		ExtraExtensions: o.Extensions, IsCA: ca, BasicConstraintsValid: true,
	}
	if o.Mutate != nil {
		o.Mutate(tmpl)
	}
	signer, signKey := tmpl, key
	if parent != nil {
		signer, signKey = parent.Certificate, parent.Key
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, signer, &key.PublicKey, signKey)
	if err != nil {
		t.Fatal(err)
	}
	c, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &Cert{Certificate: c, Key: key}
}

// TLS is the certificate as a server or client credential.
func (c *Cert) TLS() tls.Certificate {
	return tls.Certificate{Certificate: [][]byte{c.Raw}, PrivateKey: c.Key}
}

// Pool is a pool that trusts only this certificate.
func (c *Cert) Pool() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(c.Certificate)
	return p
}

// CertPEM is the certificate in PEM form.
func (c *Cert) CertPEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})
}

// WriteCert writes the certificate as PEM to dir/name and returns the path.
func (c *Cert) WriteCert(t testing.TB, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, c.CertPEM(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// WriteFiles writes the certificate and its key (PKCS#8 PEM) to dir/name.pem and
// dir/name-key.pem and returns the two paths.
func (c *Cert) WriteFiles(t testing.TB, dir, name string) (certFile, keyFile string) {
	t.Helper()
	keyDER, err := x509.MarshalPKCS8PrivateKey(c.Key)
	if err != nil {
		t.Fatal(err)
	}
	certFile = c.WriteCert(t, dir, name+".pem")
	keyFile = filepath.Join(dir, name+"-key.pem")
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile
}

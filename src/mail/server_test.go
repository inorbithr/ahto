package mail

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// testCert makes a self-signed certificate for names, and the pool that trusts it.
func testCert(t *testing.T, names ...string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true,
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	for _, n := range names {
		if ip := net.ParseIP(n); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, n)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}

// script is how the test server behaves; the zero value accepts everything over STARTTLS.
type script struct {
	implicit   bool
	noStartTLS bool
	// replies replaces the reply to a step: "greet", "ehlo", "starttls", "auth", "mail",
	// "rcpt", "data" (before the body) or "end" (after it). "drop" closes the connection
	// instead of replying, "stall" never replies.
	replies map[string]string
	// first are the replies of the first connection only.
	first map[string]string
}

type server struct {
	t    *testing.T
	sc   script
	cert tls.Certificate
	ln   net.Listener
	done chan struct{}

	mu     sync.Mutex
	conns  int
	all    []string // every line a client sent, before and after TLS
	plain  []string // the lines sent without TLS
	bodies []string
	auths  []string // decoded AUTH PLAIN
}

func startServer(t *testing.T, sc script, cert tls.Certificate) *server {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &server{t: t, sc: sc, cert: cert, ln: ln, done: make(chan struct{})}
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s.mu.Lock()
			s.conns++
			n := s.conns
			s.mu.Unlock()
			wg.Go(func() { s.serve(c, n) })
		}
	})
	t.Cleanup(func() { close(s.done); _ = ln.Close(); wg.Wait() })
	return s
}

func (s *server) port() string {
	_, p, _ := net.SplitHostPort(s.ln.Addr().String())
	return p
}

func (s *server) snapshot() (conns int, all, plain, bodies, auths []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conns, append([]string(nil), s.all...), append([]string(nil), s.plain...), append([]string(nil), s.bodies...), append([]string(nil), s.auths...)
}

func (s *server) serve(c net.Conn, n int) {
	raw := c
	defer func() { _ = raw.Close() }()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	secure := false
	if s.sc.implicit {
		c, secure = tls.Server(c, &tls.Config{Certificates: []tls.Certificate{s.cert}}), true
	}
	r := bufio.NewReader(c)
	// say answers a step; false ends the connection.
	say := func(step, def string) (string, bool) {
		reply := def
		if v, ok := s.sc.replies[step]; ok {
			reply = v
		}
		if v, ok := s.sc.first[step]; ok && n == 1 {
			reply = v
		}
		switch reply {
		case "drop":
			return reply, false
		case "stall":
			<-s.done
			return reply, false
		}
		_, err := c.Write([]byte(reply + "\r\n"))
		return reply, err == nil
	}
	line := func() (string, bool) {
		l, err := r.ReadString('\n')
		if err != nil {
			return "", false
		}
		l = strings.TrimRight(l, "\r\n")
		s.mu.Lock()
		s.all = append(s.all, l)
		if !secure {
			s.plain = append(s.plain, l)
		}
		s.mu.Unlock()
		return l, true
	}
	if _, ok := say("greet", "220 test ready"); !ok {
		return
	}
	for {
		l, ok := line()
		if !ok {
			return
		}
		verb, rest, _ := strings.Cut(l, " ")
		switch strings.ToUpper(verb) {
		case "EHLO":
			ext := "250-test\r\n250 AUTH PLAIN"
			if !secure && !s.sc.noStartTLS {
				ext = "250-test\r\n250-AUTH PLAIN\r\n250 STARTTLS"
			}
			if _, ok := say("ehlo", ext); !ok {
				return
			}
		case "HELO":
			if _, ok := say("ehlo", "250 test"); !ok {
				return
			}
		case "STARTTLS":
			reply, ok := say("starttls", "220 go")
			if !ok {
				return
			}
			if strings.HasPrefix(reply, "220") {
				c, secure = tls.Server(c, &tls.Config{Certificates: []tls.Certificate{s.cert}}), true
				r = bufio.NewReader(c)
			}
		case "AUTH":
			if _, b64, ok := strings.Cut(rest, " "); ok {
				dec, _ := base64.StdEncoding.DecodeString(b64)
				s.mu.Lock()
				s.auths = append(s.auths, string(dec))
				s.mu.Unlock()
			}
			if _, ok := say("auth", "235 ok"); !ok {
				return
			}
		case "MAIL":
			if _, ok := say("mail", "250 ok"); !ok {
				return
			}
		case "RCPT":
			if _, ok := say("rcpt", "250 ok"); !ok {
				return
			}
		case "DATA":
			reply, ok := say("data", "354 send it")
			if !ok {
				return
			}
			if !strings.HasPrefix(reply, "354") {
				continue
			}
			var body strings.Builder
			for {
				l, ok := line()
				if !ok {
					return
				}
				if l == "." {
					break
				}
				body.WriteString(strings.TrimPrefix(l, ".") + "\n")
			}
			s.mu.Lock()
			s.bodies = append(s.bodies, body.String())
			s.mu.Unlock()
			if _, ok := say("end", "250 queued"); !ok {
				return
			}
		case "QUIT":
			say("quit", "221 bye")
			return
		case "*":
			say("abort", "501 aborted")
		default:
			if _, ok := say("other", "502 no"); !ok {
				return
			}
		}
	}
}

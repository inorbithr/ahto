package monitor

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"

	"github.com/inorbithr/ahto/src/egress"
)

// The error classes of a run, the values of ahto.monitor.v1.ErrorClass.
const (
	ClassNone    uint8 = 0
	ClassDNS     uint8 = 1
	ClassRefused uint8 = 2
	ClassTimeout uint8 = 3
	ClassTLS     uint8 = 4
	ClassStatus  uint8 = 5
	ClassSlow    uint8 = 6
	ClassBlocked uint8 = 7
	ClassOther   uint8 = 8
)

// Result is what one check found: nothing but numbers.
type Result struct {
	OK          bool
	LatencyMS   uint16
	StatusClass uint8 // the hundreds digit of the HTTP status
	Class       uint8
	Detail      *Detail // nil when the prober says no more
}

// Prober runs one check. The Runner calls it from its workers, never two at once for one
// monitor. private says the monitor may reach a loopback, private or link-local address
// (its own flag and monitors.allow_private).
type Prober interface {
	Probe(ctx context.Context, it *Item, private bool) Result
}

var errBlocked = errors.New("monitor: address not allowed")

// guard refuses a socket to a special-purpose address at connect time, after the name was
// resolved, so a name that points inside the network and a rebinding answer both fail.
func guard(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || egress.Special(ap.Addr()) != "" {
		return errBlocked
	}
	return nil
}

// NetProber checks over the network. A shared client per rule: one that refuses special
// addresses and one that does not, used only for a private monitor.
type NetProber struct {
	strict, open *http.Client
	dialStrict   *net.Dialer
	dialOpen     *net.Dialer
	roots        *x509.CertPool // of a gRPC check; nil is the system's. Set by a test.
	// showable says whether the text of an answer from this address may be kept. A test changes it.
	showable func(netip.Addr) bool
}

// NewNetProber returns the prober the gateway uses. Connections are never kept alive (a
// monitor measures a fresh connection, as a visitor sees), redirects are not followed and
// no proxy from the environment is used (it would bypass the address check).
func NewNetProber() *NetProber {
	p := &NetProber{
		dialStrict: &net.Dialer{Control: guard, KeepAlive: -1},
		dialOpen:   &net.Dialer{KeepAlive: -1},
		showable:   func(a netip.Addr) bool { return egress.Special(a) == "" && !egress.HostNetwork(a) },
	}
	mk := func(d *net.Dialer) *http.Client {
		return &http.Client{
			Transport: &http.Transport{
				DialContext:            d.DialContext,
				DisableKeepAlives:      true,
				TLSHandshakeTimeout:    10 * time.Second,
				MaxResponseHeaderBytes: 16 << 10,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	p.strict, p.open = mk(p.dialStrict), mk(p.dialOpen)
	return p
}

// Probe runs the check of it.
func (p *NetProber) Probe(ctx context.Context, it *Item, private bool) Result {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(it.TimeoutMS)*time.Millisecond)
	defer cancel()
	d, c := p.dialStrict, p.strict
	if private {
		d, c = p.dialOpen, p.open
	}
	switch it.Kind {
	case KindGRPC:
		return p.probeGRPC(ctx, it, d)
	case KindTCP:
		c := newStopwatch()
		conn, err := d.DialContext(c.trace(ctx), "tcp", it.Target)
		r := Result{OK: err == nil, LatencyMS: since(c.start), Detail: &Detail{Parts: c.parts()}}
		if err != nil {
			r.Class = classify(err)
			return r
		}
		_ = conn.Close()
		return judge(it, r)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, it.Target, nil)
	if err != nil {
		return Result{Class: ClassOther}
	}
	clk := newStopwatch()
	resp, err := c.Do(req.WithContext(clk.trace(ctx)))
	r := Result{LatencyMS: since(clk.start), Detail: &Detail{}}
	if err != nil {
		r.Class, r.Detail.Parts = classify(err), clk.parts()
		return r
	}
	defer func() { _ = resp.Body.Close() }()
	r.StatusClass, r.Detail.HTTPStatus = uint8(resp.StatusCode/100), uint16(resp.StatusCode)
	if it.ExpectStatus != 0 && resp.StatusCode != it.ExpectStatus || it.ExpectStatus == 0 && (resp.StatusCode < 200 || resp.StatusCode > 299) {
		r.Class = ClassStatus
		r.Detail.Text = p.textOf(resp, private, clk.peer.Load())
		r.Detail.Parts = clk.parts()
		return r
	}
	// The body is dropped, at most 512 bytes, through io.Discard's pooled buffer.
	_, _ = io.CopyN(io.Discard, resp.Body, 512)
	r.Detail.Parts = clk.parts()
	r.OK = true
	return judge(it, r)
}

// judge fails a pass that is slower than the monitor's ceiling.
func judge(it *Item, r Result) Result {
	if r.OK && it.MaxMS > 0 && int(r.LatencyMS) > it.MaxMS {
		r.OK, r.Class = false, ClassSlow
	}
	return r
}

func since(t time.Time) uint16 { return uint16(min(time.Since(t).Milliseconds(), 65535)) }

// wsaRefused is a refused connection on Windows (WSAECONNREFUSED), which syscall.ECONNREFUSED
// is not there. No other system has an error of this number.
const wsaRefused = syscall.Errno(10061)

// classify names why a call failed, never keeping its text.
func classify(err error) uint8 {
	var (
		dns  *net.DNSError
		ua   x509.UnknownAuthorityError
		hn   x509.HostnameError
		ci   x509.CertificateInvalidError
		cv   *tls.CertificateVerificationError
		rec  tls.RecordHeaderError
		nerr net.Error
	)
	switch {
	case errors.Is(err, errBlocked):
		return ClassBlocked
	case errors.Is(err, context.DeadlineExceeded):
		return ClassTimeout
	case errors.As(err, &dns):
		return ClassDNS
	case errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, wsaRefused):
		return ClassRefused
	case errors.As(err, &ua), errors.As(err, &hn), errors.As(err, &ci), errors.As(err, &cv), errors.As(err, &rec):
		return ClassTLS
	case errors.As(err, &nerr) && nerr.Timeout():
		return ClassTimeout
	}
	return ClassOther
}

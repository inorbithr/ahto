package mail

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/smtp"
	"net/textproto"
	"strings"
	"time"
	"unicode"
)

// How long a send takes at most, all tries together, and how long one try waits to
// connect.
const (
	sendTimeout    = 10 * time.Second
	connectTimeout = 5 * time.Second
)

// Outcome is what became of a message.
type Outcome string

// The outcomes.
const (
	// Sent: the server took the message.
	Sent Outcome = "sent"
	// NotSent: it failed before the server could have taken the message.
	NotSent Outcome = "not sent"
	// Unknown: the answer to the message was lost, so it may or may not arrive. It is
	// never tried again by itself.
	Unknown Outcome = "not known"
)

// Class says why a message was not sent.
type Class string

// The classes.
const (
	ClassConnect  Class = "cannot connect"
	ClassTLS      Class = "tls"
	ClassSignIn   Class = "sign-in refused"
	ClassRejected Class = "rejected"
)

// Result is what a send came to. Err is nil when it was sent; it never holds the
// password, the recipient, or text of the server's: only a reply's code, and what is wrong with a
// certificate in ahto's words.
type Result struct {
	Outcome Outcome
	Class   Class
	Err     error
}

// Sender sends through one server.
type Sender struct {
	set     Settings
	port    string
	roots   *x509.CertPool // nil: the system's
	timeout time.Duration
}

// New returns a sender for set. It connects to nothing and reads no secret.
func New(set Settings) (*Sender, error) {
	set.SetDefaults()
	if !set.Enabled() {
		return nil, errors.New("mail is off: mail.smtp.host is not set")
	}
	if err := set.Validate(); err != nil {
		return nil, err
	}
	set.Withhold()
	port := "587"
	if set.SMTP.TLS == TLSImplicit {
		port = "465"
	}
	return &Sender{set: set, port: port, timeout: sendTimeout}, nil
}

// Send hands m to the server. It tries a second time only when the first failed before
// the message was sent, on a lost connection or a "try later" reply.
func (s *Sender) Send(ctx context.Context, m Message) Result {
	data, err := build(s.set.From, m, time.Now())
	if err != nil {
		return notSent(ClassRejected, err)
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return notSent(ClassConnect, err)
	}
	// Read for every send, so a new password needs no restart.
	password := ""
	if s.set.SMTP.User != "" {
		password, err = s.set.SMTP.Password.ReadContext(ctx)
		if err == nil && (password == "" || strings.ContainsFunc(password, unicode.IsControl)) {
			err = errors.New("it is empty, or more than one line")
		}
		if err != nil {
			return notSent(ClassSignIn, fmt.Errorf("mail.smtp.password: %w", err))
		}
	}
	res, again := s.try(ctx, data, m.To, password)
	if again && ctx.Err() == nil {
		res, _ = s.try(ctx, data, m.To, password)
	}
	return res
}

func notSent(c Class, err error) Result { return Result{Outcome: NotSent, Class: c, Err: err} }

// try is one connection; again says that a second one may help and cannot send the
// message twice.
func (s *Sender) try(ctx context.Context, data []byte, to, password string) (res Result, again bool) {
	host := s.set.SMTP.Host
	// The host is the operator's own setting, often a relay on a private network, so it
	// does not go through the rules for addresses a repository or a caller names.
	conn, err := (&net.Dialer{Timeout: connectTimeout}).DialContext(ctx, "tcp", net.JoinHostPort(host, s.port))
	if err != nil {
		return fail(ctx, "connect", ClassConnect, err)
	}
	defer func() { _ = conn.Close() }()
	// net/smtp takes no context: closing the connection ends whatever it waits for.
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()

	config := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12, RootCAs: s.roots}
	if s.set.SMTP.TLS == TLSImplicit {
		secure := tls.Client(conn, config)
		if err := secure.HandshakeContext(ctx); err != nil {
			return fail(ctx, "TLS", ClassTLS, err)
		}
		conn = secure
	}
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		return fail(ctx, "greeting", ClassRejected, err)
	}
	if err := c.Hello(s.set.From[strings.LastIndexByte(s.set.From, '@')+1:]); err != nil {
		return fail(ctx, "EHLO", ClassRejected, err)
	}
	if s.set.SMTP.TLS != TLSImplicit {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return notSent(ClassTLS, errors.New("mail: the server offers no STARTTLS, so nothing was sent")), false
		}
		if err := c.StartTLS(config); err != nil {
			return fail(ctx, "STARTTLS", ClassTLS, err)
		}
	}
	// net/smtp's PlainAuth sends the password without TLS to this machine; ahto never does.
	if state, ok := c.TLSConnectionState(); !ok || !state.HandshakeComplete {
		return notSent(ClassTLS, errors.New("mail: the connection is not TLS, so nothing was sent")), false
	}
	if s.set.SMTP.User != "" {
		if err := c.Auth(smtp.PlainAuth("", s.set.SMTP.User, password, host)); err != nil {
			return fail(ctx, "sign-in", ClassSignIn, err)
		}
	}
	if err := c.Mail(s.set.From); err != nil {
		return fail(ctx, "MAIL", ClassRejected, err)
	}
	if err := c.Rcpt(to); err != nil {
		return fail(ctx, "RCPT", ClassRejected, err)
	}
	w, err := c.Data()
	if err != nil {
		return fail(ctx, "DATA", ClassRejected, err)
	}
	if _, err := w.Write(data); err != nil {
		// The line that ends the message is not out, so the server cannot have taken it.
		res, _ := fail(ctx, "message", ClassRejected, err)
		return res, false
	}
	// Close ends the message and reads the answer. From here nothing is tried again.
	if err := w.Close(); err != nil {
		var reply *textproto.Error
		switch {
		case errors.As(err, &reply) && reply.Code/100 == 2:
		case errors.As(err, &reply) && reply.Code >= 400:
			res, _ := fail(ctx, "message", ClassRejected, err)
			return res, false
		default:
			res, _ := fail(ctx, "the answer to the message", ClassConnect, err)
			return Result{Outcome: Unknown, Err: res.Err}, false
		}
	}
	_ = c.Quit()
	return Result{Outcome: Sent}, false
}

// fail turns an error of a step into a result. class is what a refusal at that step is;
// a connection that broke or timed out is "cannot connect". The server's words are left
// out: a server can repeat the password in them.
func fail(ctx context.Context, step string, class Class, err error) (Result, bool) {
	var (
		reply   *textproto.Error
		network *net.OpError
		cert    *tls.CertificateVerificationError
		record  tls.RecordHeaderError
		timeout net.Error
	)
	switch {
	case ctx.Err() != nil:
		return notSent(ClassConnect, fmt.Errorf("mail: %s: %w", step, ctx.Err())), false
	case errors.As(err, &reply):
		return notSent(class, fmt.Errorf("mail: %s: the server answered %d", step, reply.Code)), reply.Code/100 == 4 && class != ClassTLS
	case errors.As(err, &cert):
		return notSent(ClassTLS, fmt.Errorf("mail: %s: %s", step, certProblem(cert.Err))), false
	case errors.As(err, &record):
		return notSent(ClassTLS, fmt.Errorf("mail: %s: the server does not speak TLS here", step)), false
	case errors.As(err, &timeout) && timeout.Timeout():
		return notSent(ClassConnect, fmt.Errorf("mail: %s: timed out", step)), true
	case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
		return notSent(ClassConnect, fmt.Errorf("mail: %s: the server closed the connection", step)), true
	case errors.As(err, &network):
		return notSent(ClassConnect, fmt.Errorf("mail: %s: %w", step, network)), true
	}
	return notSent(class, fmt.Errorf("mail: %s failed", step)), false
}

// certProblem says what is wrong with the server's certificate in fixed words. Go's own text
// holds the names in the certificate, which whoever answers on the way there can write.
func certProblem(err error) string {
	var (
		name    x509.HostnameError
		signer  x509.UnknownAuthorityError
		invalid x509.CertificateInvalidError
	)
	switch {
	case errors.As(err, &name):
		return "the certificate is not for mail.smtp.host"
	case errors.As(err, &signer):
		return "the certificate is signed by an authority this system does not trust"
	case errors.As(err, &invalid) && invalid.Reason == x509.Expired:
		return "the certificate has expired or is not valid yet"
	}
	return "the certificate was refused"
}

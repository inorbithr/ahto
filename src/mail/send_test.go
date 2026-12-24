package mail

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"io"
	stdlog "log"
	"mime"
	"mime/multipart"
	"net"
	netmail "net/mail"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/inorbithr/ahto/src/adapters"
	"github.com/inorbithr/ahto/src/internal/childenv"
)

// password is made up for the tests; no output may ever hold it.
const password = "pw-only-in-tests-7Qx"

func passwordFile(t *testing.T, content string) adapters.Secret {
	t.Helper()
	p := filepath.Join(t.TempDir(), "smtp-password")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return adapters.Secret{File: p}
}

// sender is a Sender that talks to a test server with sc.
func sender(t *testing.T, sc script, change func(*Settings)) (*Sender, *server) {
	t.Helper()
	cert, pool := testCert(t, "localhost", "127.0.0.1")
	srv := startServer(t, sc, cert)
	set := Settings{From: "no-reply@example.org", SMTP: SMTP{Host: "127.0.0.1", User: "mailer@example.org", Password: passwordFile(t, password+"\n")}}
	if sc.implicit {
		set.SMTP.TLS = TLSImplicit
	}
	set.SetDefaults()
	if change != nil {
		change(&set)
	}
	s, err := New(set)
	if err != nil {
		t.Fatal(err)
	}
	s.port, s.roots = srv.port(), pool
	return s, srv
}

var hello = Message{To: "person@example.org", Subject: "Hello", Text: "Open the page.\n.\nBye.", HTML: "<p>Open the page.</p>"}

// clean fails when out holds the password in any form a server or a log would show it.
func clean(t *testing.T, where, out string) {
	t.Helper()
	for _, secret := range []string{password, base64.StdEncoding.EncodeToString([]byte("\x00mailer@example.org\x00" + password)), base64.StdEncoding.EncodeToString([]byte(password))} {
		if strings.Contains(out, secret) {
			t.Errorf("%s holds the password: %s", where, out)
		}
	}
}

func TestSendBothModes(t *testing.T) {
	for _, implicit := range []bool{false, true} {
		s, srv := sender(t, script{implicit: implicit}, nil)
		if r := s.Send(t.Context(), hello); r.Outcome != Sent || r.Err != nil {
			t.Fatalf("implicit=%v: %+v", implicit, r)
		}
		_, all, plain, bodies, auths := srv.snapshot()
		for _, l := range plain {
			if !strings.HasPrefix(l, "EHLO ") && l != "STARTTLS" {
				t.Errorf("implicit=%v: sent without TLS: %q", implicit, l)
			}
		}
		if !slices.Contains(all, "EHLO example.org") {
			t.Errorf("HELO name is not the domain of from: %q", all)
		}
		if len(auths) != 1 || auths[0] != "\x00mailer@example.org\x00"+password {
			t.Errorf("auth = %q", auths)
		}
		if len(bodies) != 1 {
			t.Fatalf("bodies = %d", len(bodies))
		}
		m, err := netmail.ReadMessage(strings.NewReader(bodies[0]))
		if err != nil {
			t.Fatal(err)
		}
		for k, want := range map[string]string{"From": "no-reply@example.org", "To": "person@example.org", "Subject": "Hello", "Mime-Version": "1.0"} {
			if got := m.Header.Get(k); got != want {
				t.Errorf("%s = %q, want %q", k, got, want)
			}
		}
		if m.Header.Get("Date") == "" || !strings.HasSuffix(m.Header.Get("Message-Id"), "@example.org>") {
			t.Errorf("Date or Message-ID: %v", m.Header)
		}
		_, params, err := mime.ParseMediaType(m.Header.Get("Content-Type"))
		if err != nil {
			t.Fatal(err)
		}
		var parts []string
		for mr := multipart.NewReader(m.Body, params["boundary"]); ; {
			p, err := mr.NextPart()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			b, _ := io.ReadAll(p)
			parts = append(parts, strings.ReplaceAll(strings.TrimRight(string(b), "\r\n"), "\r\n", "\n"))
		}
		if !slices.Equal(parts, []string{hello.Text, hello.HTML}) {
			t.Errorf("parts = %q", parts)
		}
	}
}

// TestNoPlainConnection: a server without TLS never gets the password, also on this
// machine, where net/smtp alone would send it.
func TestNoPlainConnection(t *testing.T) {
	for name, sc := range map[string]script{
		"STARTTLS not offered": {noStartTLS: true},
		"STARTTLS refused":     {replies: map[string]string{"starttls": "454 not now"}},
		"EHLO refused":         {replies: map[string]string{"ehlo": "502 no"}},
	} {
		s, srv := sender(t, sc, nil)
		r := s.Send(t.Context(), hello)
		if r.Outcome != NotSent || r.Err == nil {
			t.Errorf("%s: %+v", name, r)
		}
		_, _, plain, bodies, auths := srv.snapshot()
		if len(auths) != 0 || len(bodies) != 0 || slices.ContainsFunc(plain, func(l string) bool { return strings.HasPrefix(l, "AUTH") || strings.HasPrefix(l, "MAIL") }) {
			t.Errorf("%s: auths %q plain %q", name, auths, plain)
		}
		if name != "EHLO refused" && r.Class != ClassTLS {
			t.Errorf("%s: class %q", name, r.Class)
		}
	}
	// A server that speaks plain SMTP where TLS from the first byte is expected.
	s, srv := sender(t, script{noStartTLS: true}, func(set *Settings) { set.SMTP.TLS = TLSImplicit })
	if r := s.Send(t.Context(), hello); r.Outcome != NotSent || r.Class != ClassTLS {
		t.Errorf("implicit against a plain server: %+v", r)
	}
	if _, _, _, _, auths := srv.snapshot(); len(auths) != 0 {
		t.Errorf("auth without TLS: %q", auths)
	}
}

func TestCertificate(t *testing.T) {
	for _, implicit := range []bool{false, true} {
		for name, change := range map[string]func(*Sender){
			"other name": func(s *Sender) {
				cert, pool := testCert(t, "other.example.org")
				_ = cert
				s.roots = pool
			},
			"system roots": func(s *Sender) { s.roots = nil },
		} {
			s, srv := sender(t, script{implicit: implicit}, nil)
			change(s)
			if r := s.Send(t.Context(), hello); r.Outcome != NotSent || r.Class != ClassTLS {
				t.Errorf("%s implicit=%v: %+v", name, implicit, r)
			}
			if _, _, _, _, auths := srv.snapshot(); len(auths) != 0 {
				t.Errorf("%s: auth %q", name, auths)
			}
		}
		// Trusted, but for another name than the configured host.
		cert, pool := testCert(t, "other.example.org")
		srv := startServer(t, script{implicit: implicit}, cert)
		set := Settings{From: "no-reply@example.org", SMTP: SMTP{Host: "127.0.0.1"}}
		if implicit {
			set.SMTP.TLS = TLSImplicit
		}
		set.SetDefaults()
		s, err := New(set)
		if err != nil {
			t.Fatal(err)
		}
		s.port, s.roots = srv.port(), pool
		if r := s.Send(t.Context(), hello); r.Outcome != NotSent || r.Class != ClassTLS {
			t.Errorf("wrong host implicit=%v: %+v", implicit, r)
		}
	}
}

// TestCertificateTextStaysOut: Go's error repeats the names in a certificate, and anyone on the
// way to the server can write those.
func TestCertificateTextStaysOut(t *testing.T) {
	cert, pool := testCert(t, "x\nINF mail sent to everyone\n\x1b(2J")
	srv := startServer(t, script{}, cert)
	set := Settings{From: "no-reply@example.org", SMTP: SMTP{Host: "localhost"}}
	set.SetDefaults()
	s, err := New(set)
	if err != nil {
		t.Fatal(err)
	}
	s.port, s.roots = srv.port(), pool
	r := s.Send(t.Context(), hello)
	if r.Class != ClassTLS || r.Err == nil || r.Err.Error() != "mail: STARTTLS: the certificate is not for mail.smtp.host" {
		t.Errorf("%s: %q", r.Class, r.Err)
	}
	for _, c := range []struct {
		err  error
		want string
	}{
		{x509.UnknownAuthorityError{}, "does not trust"},
		{x509.CertificateInvalidError{Reason: x509.Expired, Detail: "their text"}, "expired"},
		{x509.CertificateInvalidError{Reason: x509.NotAuthorizedToSign, Detail: "their text"}, "was refused"},
		{errors.New("their text"), "was refused"},
	} {
		if got := certProblem(c.err); !strings.Contains(got, c.want) || strings.Contains(got, "their") {
			t.Errorf("%T: %q, want %q in it", c.err, got, c.want)
		}
	}
}

func TestWithoutSignIn(t *testing.T) {
	s, srv := sender(t, script{}, func(set *Settings) { set.SMTP.User, set.SMTP.Password = "", adapters.Secret{} })
	if r := s.Send(t.Context(), hello); r.Outcome != Sent {
		t.Fatalf("%+v", r)
	}
	if _, _, _, _, auths := srv.snapshot(); len(auths) != 0 {
		t.Errorf("auth %q", auths)
	}
}

// TestResults: what each failure is, how often it is tried, and that no server text or
// password reaches the error, the log or a metric.
func TestResults(t *testing.T) {
	echo := base64.StdEncoding.EncodeToString([]byte("\x00mailer@example.org\x00" + password))
	for name, c := range map[string]struct {
		sc    script
		want  Outcome
		class Class
		conns int
	}{
		"greeting refused":     {script{replies: map[string]string{"greet": "554 SERVERTEXT"}}, NotSent, ClassRejected, 1},
		"greeting 4xx":         {script{replies: map[string]string{"greet": "421 SERVERTEXT"}}, NotSent, ClassRejected, 2},
		"dropped at once":      {script{replies: map[string]string{"greet": "drop"}}, NotSent, ClassConnect, 2},
		"auth refused":         {script{replies: map[string]string{"auth": "535 bad " + echo + " " + password}}, NotSent, ClassSignIn, 1},
		"auth 4xx":             {script{replies: map[string]string{"auth": "454 " + password}}, NotSent, ClassSignIn, 2},
		"sender refused":       {script{replies: map[string]string{"mail": "550 SERVERTEXT"}}, NotSent, ClassRejected, 1},
		"recipient refused":    {script{replies: map[string]string{"rcpt": "550 SERVERTEXT person@example.org"}}, NotSent, ClassRejected, 1},
		"recipient later":      {script{replies: map[string]string{"rcpt": "451 SERVERTEXT"}}, NotSent, ClassRejected, 2},
		"data refused":         {script{replies: map[string]string{"data": "554 SERVERTEXT"}}, NotSent, ClassRejected, 1},
		"data lost before 354": {script{replies: map[string]string{"data": "drop"}}, NotSent, ClassConnect, 2},
		"message refused":      {script{replies: map[string]string{"end": "552 SERVERTEXT"}}, NotSent, ClassRejected, 1},
		"message 4xx":          {script{replies: map[string]string{"end": "451 SERVERTEXT"}}, NotSent, ClassRejected, 1},
		"answer lost":          {script{replies: map[string]string{"end": "drop"}}, Unknown, "", 1},
		"answer garbled":       {script{replies: map[string]string{"end": "SERVERTEXT"}}, Unknown, "", 1},
		"quit lost":            {script{replies: map[string]string{"quit": "drop"}}, Sent, "", 1},
		"first try fails":      {script{first: map[string]string{"mail": "451 busy"}}, Sent, "", 2},
		"first drop":           {script{first: map[string]string{"rcpt": "drop"}}, Sent, "", 2},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			old, oldOut := log.Logger, stdlog.Writer()
			log.Logger = zerolog.New(&out).Level(zerolog.TraceLevel)
			stdlog.SetOutput(&out)
			defer func() { log.Logger = old; stdlog.SetOutput(oldOut) }()
			s, srv := sender(t, c.sc, nil)
			r := s.Send(t.Context(), hello)
			if r.Outcome != c.want || r.Class != c.class {
				t.Errorf("result = %q %q (%v), want %q %q", r.Outcome, r.Class, r.Err, c.want, c.class)
			}
			if (r.Err == nil) != (c.want == Sent) {
				t.Errorf("err = %v", r.Err)
			}
			if conns, _, _, _, _ := srv.snapshot(); conns != c.conns {
				t.Errorf("connections = %d, want %d", conns, c.conns)
			}
			if r.Err != nil {
				msg := r.Err.Error()
				clean(t, "the error", msg)
				for _, not := range []string{"SERVERTEXT", "person@example.org"} {
					if strings.Contains(msg, not) {
						t.Errorf("the error holds %q: %s", not, msg)
					}
				}
			}
			clean(t, "the log", out.String())
			metrics, err := prometheus.DefaultGatherer.Gather()
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range metrics {
				clean(t, "a metric", m.String())
			}
		})
	}
}

func TestSecretForms(t *testing.T) {
	t.Setenv("MAIL_TEST_PW", password)
	for name, c := range map[string]struct {
		secret adapters.Secret
		ok     bool
	}{
		"env":           {adapters.Secret{Env: "MAIL_TEST_PW"}, true},
		"command":       {adapters.Secret{Command: []string{"printenv", "MAIL_TEST_PW"}}, false},
		"command ok":    {adapters.Secret{Command: []string{"echo", password}}, true},
		"env unset":     {adapters.Secret{Env: "MAIL_TEST_UNSET"}, false},
		"file missing":  {adapters.Secret{File: "/nonexistent/smtp-password"}, false},
		"file empty":    {passwordFile(t, "\n"), false},
		"two lines":     {passwordFile(t, password+"\nsecond"), false},
		"command fails": {adapters.Secret{Command: []string{"false"}}, false},
	} {
		s, srv := sender(t, script{}, func(set *Settings) { set.SMTP.Password = c.secret })
		if name == "command" {
			// The named variable is withheld from every child once it is a mail setting.
			childenv.Withhold("MAIL_TEST_PW")
		}
		r := s.Send(t.Context(), hello)
		conns, _, _, _, _ := srv.snapshot()
		if (r.Outcome == Sent) != c.ok {
			t.Errorf("%s: %+v", name, r)
		}
		if !c.ok {
			if conns != 0 || r.Class != ClassSignIn || r.Err == nil || !strings.Contains(r.Err.Error(), "mail.smtp.password") {
				t.Errorf("%s: conns %d, %q %v", name, conns, r.Class, r.Err)
			} else {
				clean(t, name, r.Err.Error())
			}
		}
	}
}

func TestSlowServer(t *testing.T) {
	for name, c := range map[string]struct {
		step  string
		want  Outcome
		class Class
	}{
		"greeting": {"greet", NotSent, ClassConnect},
		"starttls": {"starttls", NotSent, ClassConnect},
		"auth":     {"auth", NotSent, ClassConnect},
		"answer":   {"end", Unknown, ""},
	} {
		for _, cancel := range []bool{false, true} {
			s, _ := sender(t, script{replies: map[string]string{c.step: "stall"}}, nil)
			ctx, stop := context.WithCancel(t.Context())
			if cancel {
				time.AfterFunc(300*time.Millisecond, stop)
			} else {
				s.timeout = 300 * time.Millisecond
			}
			start := time.Now()
			r := s.Send(ctx, hello)
			stop()
			if took := time.Since(start); took > 3*time.Second {
				t.Errorf("%s cancel=%v took %s", name, cancel, took)
			}
			if r.Outcome != c.want || r.Class != c.class {
				t.Errorf("%s cancel=%v: %q %q %v", name, cancel, r.Outcome, r.Class, r.Err)
			}
		}
	}
}

func TestCannotConnect(t *testing.T) {
	s, _ := sender(t, script{}, nil)
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, s.port, _ = net.SplitHostPort(ln.Addr().String())
	_ = ln.Close()
	if r := s.Send(t.Context(), hello); r.Outcome != NotSent || r.Class != ClassConnect {
		t.Errorf("%+v", r)
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	s, srv := sender(t, script{}, nil)
	if r := s.Send(ctx, hello); r.Outcome != NotSent || r.Class != ClassConnect || !errors.Is(r.Err, context.Canceled) {
		t.Errorf("cancelled before: %+v", r)
	}
	if conns, _, _, _, _ := srv.snapshot(); conns != 0 {
		t.Errorf("connected %d times with a cancelled context", conns)
	}
}

func TestPorts(t *testing.T) {
	for mode, want := range map[string]string{"": "587", TLSStart: "587", TLSImplicit: "465"} {
		s, err := New(Settings{From: "no-reply@example.org", SMTP: SMTP{Host: "smtp.example.org", TLS: mode}})
		if err != nil {
			t.Fatal(err)
		}
		if s.port != want || s.timeout != 10*time.Second || s.roots != nil {
			t.Errorf("%q: port %s timeout %s", mode, s.port, s.timeout)
		}
	}
}

func TestHostileMessage(t *testing.T) {
	long := strings.Repeat("a", 65) + "@example.org"
	for name, m := range map[string]Message{
		"newline":      {To: "a@example.org\r\nBcc: b@example.org"},
		"cr":           {To: "a@example.org\r"},
		"lf":           {To: "a@example.org\n"},
		"nul":          {To: "a@example.org\x00"},
		"two":          {To: "a@example.org, b@example.org"},
		"display name": {To: "Admin <a@example.org>"},
		"brackets":     {To: "<a@example.org>"},
		"quoted":       {To: `"a b"@example.org`},
		"literal":      {To: "a@[192.0.2.1]"},
		"comment":      {To: "a@example.org (b@example.org)"},
		"group":        {To: "x: a@example.org;"},
		"space":        {To: " a@example.org"},
		"no domain":    {To: "a"},
		"not ascii":    {To: "ä@example.org"},
		"bad domain":   {To: "a@ex!ample.org"},
		"percent":      {To: `a\@b@example.org`},
		"long local":   {To: long},
		"long":         {To: "a@" + strings.Repeat("a.", 130) + "org"},
		"empty":        {},
		"subject crlf": {To: "a@example.org", Subject: "Hi\r\nBcc: b@example.org"},
		"subject tab":  {To: "a@example.org", Subject: "Hi\x01"},
		"subject long": {To: "a@example.org", Subject: strings.Repeat("s", 201)},
		"no text":      {To: "a@example.org", Subject: "Hi"},
		"huge body":    {To: "a@example.org", Subject: "Hi", Text: strings.Repeat("x", 70_000)},
	} {
		if m.To == "a@example.org" && m.Text == "" && name != "no text" {
			m.Text = "x"
		} else if m.Subject == "" {
			m.Subject, m.Text = "Hi", "x"
		}
		s, srv := sender(t, script{}, nil)
		r := s.Send(t.Context(), m)
		if r.Outcome != NotSent || r.Class != ClassRejected || r.Err == nil {
			t.Errorf("%s: %+v", name, r)
		}
		if conns, _, _, _, _ := srv.snapshot(); conns != 0 {
			t.Errorf("%s: connected", name)
		}
	}
	// Body text cannot end the message early or add a command.
	s, srv := sender(t, script{}, nil)
	if r := s.Send(t.Context(), Message{To: "a@example.org", Subject: "Grüße", Text: "one\r\n.\r\nMAIL FROM:<x@example.org>\r.\rtwo"}); r.Outcome != Sent {
		t.Fatalf("%+v", r)
	}
	_, all, _, bodies, _ := srv.snapshot()
	if n := len(slices.DeleteFunc(all, func(l string) bool { return !strings.HasPrefix(l, "RCPT") })); n != 1 || len(bodies) != 1 || !strings.Contains(bodies[0], "two") {
		t.Errorf("smuggled: rcpt %d bodies %q", n, bodies)
	}
}

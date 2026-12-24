// Package mail sends one email through the SMTP server the operator named, over TLS
// only (RFC 0072). It is off unless mail.smtp.host is set, and it sends nothing by
// itself: a caller hands it a message and gets back what became of it.
package mail

import (
	"errors"
	"fmt"
	"net"
	netmail "net/mail"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/inorbithr/ahto/src/adapters"
	"github.com/inorbithr/ahto/src/internal/childenv"
)

// The ways to TLS. There is no third: ahto never sends over a plain connection.
const (
	// TLSStart connects and upgrades with STARTTLS, on port 587.
	TLSStart = "starttls"
	// TLSImplicit speaks TLS from the first byte, on port 465.
	TLSImplicit = "implicit"
)

// Settings are the mail.* settings.
type Settings struct {
	// From is the address every mail is from.
	From string `yaml:"from"`
	// LinkOrigin is the https origin links in a mail start with, one of the gateway's
	// own (protocol.origins), so a link never comes from a request.
	LinkOrigin string `yaml:"link_origin"`
	// SMTP is the server that takes the mail.
	SMTP SMTP `yaml:"smtp"`
}

// SMTP is the server mail is handed to.
type SMTP struct {
	// Host is its name or address; empty (the default) means mail is off.
	Host string `yaml:"host"`
	// TLS is starttls (the default) or implicit.
	TLS string `yaml:"tls"`
	// User signs in, together with Password; both may be left out.
	User string `yaml:"user"`
	// Password says where the password is, never what it is.
	Password adapters.Secret `yaml:"password"`
}

// SetDefaults fills in what was left out.
func (s *Settings) SetDefaults() {
	if s.SMTP.TLS == "" {
		s.SMTP.TLS = TLSStart
	}
}

// Enabled reports whether mail is on.
func (s Settings) Enabled() bool { return s.SMTP.Host != "" }

var domain = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$`)

// CheckAddress accepts one plain address and nothing else: no name, no brackets, no
// quotes, no address literal, ASCII only, so it can stand in a header and an SMTP
// command as it is. The error does not repeat the address.
func CheckAddress(a string) error {
	bad := errors.New("not one plain email address (name@example.org)")
	if len(a) > 254 || strings.ContainsFunc(a, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return bad
	}
	p, err := netmail.ParseAddress(a)
	if err != nil || p.Name != "" || p.Address != a {
		return bad
	}
	at := strings.LastIndexByte(a, '@')
	if at < 1 || at > 64 || !domain.MatchString(a[at+1:]) {
		return bad
	}
	return nil
}

// Validate reports every problem of the settings, each by its key.
func (s Settings) Validate() error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	switch s.SMTP.TLS {
	case "", TLSStart, TLSImplicit:
	default:
		bad("mail.smtp.tls: %q is not %s or %s", s.SMTP.TLS, TLSStart, TLSImplicit)
	}
	if h := s.SMTP.Host; h != "" && net.ParseIP(h) == nil && !domain.MatchString(h) {
		bad("mail.smtp.host: %q is not a host name or an address (no scheme, no port)", h)
	}
	switch {
	case s.From == "" && s.Enabled():
		bad("mail.from: set it, mail.smtp.host is set")
	case s.From != "":
		if err := CheckAddress(s.From); err != nil {
			bad("mail.from: %w", err)
		}
	}
	if (s.SMTP.User == "") != s.SMTP.Password.IsZero() {
		bad("mail.smtp: set user and password together, or neither")
	}
	if strings.ContainsFunc(s.SMTP.User, unicode.IsControl) {
		bad("mail.smtp.user: holds a control character")
	}
	if err := s.SMTP.Password.Validate(); err != nil {
		bad("mail.smtp.password: %w", err)
	}
	if v := s.SMTP.Password.Env; v != "" && childenv.Needed(v) {
		bad("mail.smtp.password.env: %s is a variable the programs ahto starts need: use one of its own", v)
	}
	if o := s.LinkOrigin; o != "" {
		if u, err := url.Parse(o); err != nil || u.Scheme != "https" || u.Hostname() == "" || o != "https://"+u.Host {
			bad("mail.link_origin: not an origin, https://host[:port]")
		}
	}
	return errors.Join(errs...)
}

// CheckOrigin reports a link_origin that is none of the gateway's origins.
func (s Settings) CheckOrigin(origins []string) error {
	same := func(o string) string { return strings.TrimSuffix(strings.ToLower(o), ":443") }
	if s.LinkOrigin == "" || slices.ContainsFunc(origins, func(o string) bool { return same(o) == same(s.LinkOrigin) }) {
		return nil
	}
	return errors.New("mail.link_origin: not one of protocol.origins")
}

// Withhold keeps the variable that holds the password from every program the gateway starts.
// Call it as soon as the settings are loaded.
func (s Settings) Withhold() { childenv.Withhold(s.SMTP.Password.Env) }

// StripSecret returns env without the password's variable, for a program a caller
// outside src/ starts with ahto's whole environment.
func StripSecret(env []string) []string { return childenv.Strip(env) }

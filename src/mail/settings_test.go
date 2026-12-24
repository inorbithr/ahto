package mail

import (
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/adapters"
)

func TestSettings(t *testing.T) {
	ok := func() Settings {
		return Settings{From: "no-reply@example.org", LinkOrigin: "https://ahto.example.org",
			SMTP: SMTP{Host: "smtp.example.org", TLS: TLSStart, User: "mailer@example.org", Password: adapters.Secret{File: "/etc/ahto/smtp-password"}}}
	}
	var off Settings
	off.SetDefaults()
	if off.Enabled() || off.Validate() != nil {
		t.Fatalf("the default is not off and valid: %v %v", off.Enabled(), off.Validate())
	}
	if _, err := New(off); err == nil {
		t.Error("a sender from settings that are off")
	}
	if err := ok().Validate(); err != nil || !ok().Enabled() {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		change func(*Settings)
		key    string
	}{
		"plain mode":        {func(s *Settings) { s.SMTP.TLS = "none" }, "mail.smtp.tls"},
		"port in host":      {func(s *Settings) { s.SMTP.Host = "smtp.example.org:25" }, "mail.smtp.host"},
		"url as host":       {func(s *Settings) { s.SMTP.Host = "smtp://smtp.example.org" }, "mail.smtp.host"},
		"newline in host":   {func(s *Settings) { s.SMTP.Host = "smtp.example.org\n" }, "mail.smtp.host"},
		"no from":           {func(s *Settings) { s.From = "" }, "mail.from"},
		"from with name":    {func(s *Settings) { s.From = "ahto <no-reply@example.org>" }, "mail.from"},
		"user alone":        {func(s *Settings) { s.SMTP.Password = adapters.Secret{} }, "mail.smtp"},
		"password alone":    {func(s *Settings) { s.SMTP.User = "" }, "mail.smtp"},
		"user with newline": {func(s *Settings) { s.SMTP.User = "a\nb" }, "mail.smtp.user"},
		"two secrets":       {func(s *Settings) { s.SMTP.Password.Env = "X" }, "mail.smtp.password"},
		"base variable":     {func(s *Settings) { s.SMTP.Password = adapters.Secret{Env: "HOME"} }, "mail.smtp.password.env"},
		"proxy variable":    {func(s *Settings) { s.SMTP.Password = adapters.Secret{Env: "HTTPS_PROXY"} }, "mail.smtp.password.env"},
		"http origin":       {func(s *Settings) { s.LinkOrigin = "http://ahto.example.org" }, "mail.link_origin"},
		"origin with path":  {func(s *Settings) { s.LinkOrigin = "https://ahto.example.org/x" }, "mail.link_origin"},
		"origin with login": {func(s *Settings) { s.LinkOrigin = "https://u:p@ahto.example.org" }, "mail.link_origin"},
	} {
		s := ok()
		c.change(&s)
		if err := s.Validate(); err == nil || !strings.Contains(err.Error(), c.key) {
			t.Errorf("%s: %v, want %s", name, err, c.key)
		}
	}
	for origins, wantErr := range map[string]bool{"https://ahto.example.org": false, "https://AHTO.example.org:443": false, "https://other.example.org": true, "": true, "https://ahto.example.org:8443": true} {
		if err := ok().CheckOrigin(strings.Fields(origins)); (err != nil) != wantErr {
			t.Errorf("origins %q: %v", origins, err)
		}
	}
	if err := off.CheckOrigin(nil); err != nil {
		t.Errorf("no link_origin: %v", err)
	}
}

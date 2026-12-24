package cli

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/mail"
)

// mailPassword is made up for the tests; no output may ever hold it.
const mailPassword = "pw-only-in-tests-9Zk"

const mailOn = `mail:
  from: no-reply@example.org
  smtp:
    host: smtp.example.org
    user: mailer@example.org
    password: %s
`

func TestMailIsOffByDefault(t *testing.T) {
	out, err := runCLI(t, "", "config")
	if err != nil {
		t.Fatal(err)
	}
	var s Settings
	s.SetDefaults(config.Development)
	if s.Mail.Enabled() || s.Mail.SMTP.TLS != mail.TLSStart || !strings.Contains(out, "tls: starttls") {
		t.Errorf("default mail settings: %+v\n%s", s.Mail, out)
	}
}

// TestMailPasswordStaysSecret: neither a printed config nor a mistake in it shows the
// password, and its variable is gone from the programs ahto starts.
func TestMailPasswordStaysSecret(t *testing.T) {
	file := filepath.Join(t.TempDir(), "smtp-password")
	if err := os.WriteFile(file, []byte(mailPassword), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MAIL_CLI_TEST_PW", mailPassword)
	for _, ref := range []string{"{file: " + file + "}", "{env: MAIL_CLI_TEST_PW}", "{command: [cat, " + file + "]}"} {
		out, errOut, err := runCLI2(t, fmt.Sprintf(mailOn, ref), "config")
		if err != nil || strings.Contains(out+errOut, mailPassword) {
			t.Errorf("%s: %v\n%s%s", ref, err, out, errOut)
		}
	}
	kept := mail.StripSecret([]string{"MAIL_CLI_TEST_PW=x", "OTHER=y"})
	if !slices.Equal(kept, []string{"OTHER=y"}) {
		t.Errorf("the variable still reaches programs: %q", kept)
	}
	// The password itself written where its place belongs.
	for _, body := range []string{
		fmt.Sprintf(mailOn, mailPassword),
		fmt.Sprintf(mailOn, "["+mailPassword+"]"),
		fmt.Sprintf(mailOn, "{value: "+mailPassword+"}"),
	} {
		out, errOut, err := runCLI2(t, body, "config")
		if err == nil || strings.Contains(out+errOut+err.Error(), mailPassword) {
			t.Errorf("a password in the file: %v\n%s", err, errOut)
		}
	}
}

func TestMailLinkOrigin(t *testing.T) {
	body := "mail:\n  link_origin: https://ahto.example.org\nprotocol:\n  origins: [%s]\n"
	if _, err := runCLI(t, fmt.Sprintf(body, "https://ahto.example.org"), "config"); err != nil {
		t.Error(err)
	}
	if _, err := runCLI(t, fmt.Sprintf(body, "https://other.example.org"), "config"); err == nil || !strings.Contains(err.Error(), "mail.link_origin") {
		t.Errorf("another origin: %v", err)
	}
}

// TestMailSettingsAreLocked: no page and no API saves any mail.* key, and the list shows
// no password.
func TestMailSettingsAreLocked(t *testing.T) {
	saved := filepath.Join(t.TempDir(), "settings.yaml")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", saved)
	t.Setenv(EnvPrefix+"ENV", "development")
	t.Setenv(EnvPrefix+"PUBLIC", "")
	t.Setenv(EnvPrefix+"LOG_LEVEL", "")
	t.Setenv(EnvPrefix+"MAIL_FROM", "no-reply@example.org")
	t.Setenv(EnvPrefix+"MAIL_SMTP_HOST", "smtp.example.org")
	t.Setenv(EnvPrefix+"MAIL_SMTP_USER", "mailer@example.org")
	t.Setenv(EnvPrefix+"MAIL_SMTP_PASSWORD_ENV", "MAIL_LOCK_TEST_PW")
	t.Setenv("MAIL_LOCK_TEST_PW", mailPassword)
	var logs bytes.Buffer
	defer func(l zerolog.Logger) { log.Logger = l }(log.Logger)

	var keys []string
	for _, f := range config.Fields[Settings]() {
		if f.Path[0] == "mail" {
			keys = append(keys, f.Key())
		}
	}
	if len(keys) != 8 {
		t.Fatalf("mail keys: %q", keys)
	}
	serveSettings(t, nil, func(h http.Handler) {
		log.Logger = log.Output(&logs)
		var list settingsList
		if code := call(t, h, http.MethodGet, "", &list); code != http.StatusOK {
			t.Fatalf("list: %d", code)
		}
		if text := fmt.Sprint(list); strings.Contains(text, mailPassword) {
			t.Errorf("the settings list holds the password: %s", text)
		}
		for _, key := range keys {
			if l := list.get(key); l.Key != key || l.Editable || l.LockedReason == "" {
				t.Errorf("%s not locked: %+v", key, l)
			}
		}
		for _, key := range append(keys, "mail", "mail.smtp", "mail.smtp.password", "mail.smtp.port") {
			for _, body := range []string{`{"values": {"` + key + `": "x"}}`, `{"reset": ["` + key + `"]}`} {
				if code := call(t, h, http.MethodPost, body, nil); code == http.StatusOK {
					t.Errorf("saved %s", body)
				}
			}
		}
	})
	if data, err := os.ReadFile(saved); err == nil && strings.Contains(string(data), "mail") {
		t.Errorf("saved: %s", data)
	}
	if strings.Contains(logs.String(), mailPassword) {
		t.Errorf("the log holds the password: %s", logs.String())
	}
}

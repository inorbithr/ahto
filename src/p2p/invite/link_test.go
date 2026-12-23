package invite

import (
	"strings"
	"testing"
	"time"
)

// secret stands for an invite: no error may hold it, or any piece of it.
const secret = "zq00zq11zq22zq33zq44zq55zq66zq77" // made up

func TestReadLink(t *testing.T) {
	link := "ahto://join#v=1&i=" + secret + "&f=ab12cd34&n=home%20net%26x"
	for _, c := range []struct {
		name, text, apart string
		want              Given
	}{
		{"bare", secret, "AB12 ", Given{Invite: secret, Fingerprint: "AB12 "}},
		{"bare untouched", " garbage\n", "", Given{Invite: " garbage\n"}},
		{"app link", " " + link + "\n", "", Given{Invite: secret, Fingerprint: "ab12cd34", Link: true, LinkFingerprint: true}},
		{"web link", strings.Replace(link, "ahto://join", "https://ahto.dev/join", 1), " AB12 CD34 ", Given{Invite: secret, Fingerprint: "ab12cd34", Link: true, LinkFingerprint: true}},
		{"percent-decoded", "ahto://join#v=%31&i=a%2Db%5F&f=AB12%20CD%2034", "", Given{Invite: "a-b_", Fingerprint: "ab12cd34", Link: true, LinkFingerprint: true}},
		{"no f", "ahto://join#v=1&i=x", "typed", Given{Invite: "x", Fingerprint: "typed", Link: true}},
	} {
		got, err := ReadLink(c.text, c.apart)
		if err != nil || got != c.want {
			t.Errorf("%s: %+v, %v; want %+v", c.name, got, err, c.want)
		}
	}

	q := "v=1&i=" + secret + "&f=ab12cd34"
	for _, c := range []struct{ name, text, apart, says string }{
		{"other host", "https://example.org/join#" + q, "", "not an invite link"},
		{"longer path", "ahto://joinx#" + q, "", "not an invite link"},
		{"plain http", "http://ahto.dev/join#" + q, "", "not an invite link"},
		{"trailing slash", "https://ahto.dev/join/#" + q, "", "not an invite link"},
		{"query before fragment", "https://ahto.dev/join?x=1#" + q, "", "not an invite link"},
		{"query form", "ahto://join?" + q, "", "not an invite link"},
		{"no fragment", "ahto://join/" + secret, "", "not an invite link"},
		{"version 2", "ahto://join#v=2&i=" + secret + "&new=1", "", "version"},
		{"no version", "ahto://join#i=" + secret, "", "version"},
		{"secret as version", "ahto://join#v=" + secret, "", "version"},
		{"secret as key", "ahto://join#v=1&" + secret + "=1", "", "other than"},
		{"no =", "ahto://join#v=1&" + secret, "", "no `=`"},
		{"twice", "ahto://join#" + q + "&i=" + secret, "", "twice"},
		{"bad escape", "ahto://join#v=1&i=" + secret + "%zz", "", "percent-encoded"},
		{"no invite", "ahto://join#v=1", "", "no invite"},
		{"empty invite", "ahto://join#v=1&i=&f=ab", "", "no invite"},
		{"empty f", "ahto://join#v=1&i=" + secret + "&f=", "", "not hex"},
		{"secret as f", "ahto://join#v=1&i=x&f=" + secret, "", "not hex"},
		{"two fingerprints", "ahto://join#" + q, "ffff", "differ"},
		{"link as fingerprint", "ahto://join#" + q, "ahto://join#" + q, "differ"},
	} {
		got, err := ReadLink(c.text, c.apart)
		if err == nil || !strings.Contains(err.Error(), c.says) || got != (Given{}) {
			t.Errorf("%s: %+v, %v; want %q", c.name, got, err, c.says)
		}
		if err != nil {
			noSecret(t, c.name, err.Error())
		}
	}
}

func noSecret(t *testing.T, name, text string) {
	t.Helper()
	low := strings.ToLower(text)
	for i := 0; i+8 <= len(secret); i++ {
		if strings.Contains(low, strings.ToLower(secret[i:i+8])) {
			t.Errorf("%s: the text holds a piece of the invite: %s", name, text)
			return
		}
	}
}

// Open compares fingerprints by their key, and does not quote one that is too long to be one.
func TestOpenFingerprintCompare(t *testing.T) {
	text, fp := readGolden(t)
	text, fp = strings.TrimSpace(text), strings.TrimSpace(fp)
	at := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	spaced := " " + strings.ToUpper(fp[:8]) + " \t" + fp[8:] + "\n"
	if _, _, err := Open(text, spaced, at); err != nil {
		t.Errorf("spaces and capitals: %v", err)
	}
	_, _, err := Open(text, "ahto://join#v=1&i="+strings.Repeat(secret, 4), at)
	if err == nil || !strings.Contains(err.Error(), "not the one given") {
		t.Fatalf("a link as the fingerprint: %v", err)
	}
	noSecret(t, "open", err.Error())
}

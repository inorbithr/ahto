package secscan

import (
	"fmt"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/secscan/secscantest"
)

// verdicts is each candidate as "check excerpt" and its verdict: "HIT" or the reason.
func verdicts(cs []Candidate) map[string]string {
	m := map[string]string{}
	for _, c := range cs {
		v := "HIT"
		if c.Dismissed != "" {
			v = c.Dismissed
		}
		m[c.Check+" "+c.Excerpt] = v
	}
	return m
}

// lines is each candidate as "line check excerpt: verdict", the verdict HIT or the reason.
func lines(cs []Candidate) []string {
	var out []string
	for _, c := range cs {
		v := "HIT"
		if c.Dismissed != "" {
			v = c.Dismissed
		}
		out = append(out, fmt.Sprintf("%d %s %s: %s", c.Line, c.Check, c.Excerpt, v))
	}
	return out
}

// A published page's secrets and what only looks like one: a real-shaped key is a hit,
// shown by its first characters; the "sk-ant-…" of a form, a prefix alone, repeated
// characters, a placeholder and a low-entropy body are dismissed with the reason; a key
// the exact shapes miss is still a hit; no value leaves the package.
func TestCandidates(t *testing.T) {
	fake := secscantest.Fake()
	page := strings.Join([]string{
		`["` + fake["anthropic-key"] + `",`,
		`"<input placeholder=\"sk-ant-…\">",`,
		`"sk-ant-...", "sk-ant-",`,
		`"ghp_` + strings.Repeat("0", 36) + `", "ghp_` + strings.Repeat("ab", 18) + `",`,
		`"sk-ant-` + strings.Repeat("Qw3rTy7uIo9pAs2dFg", 2) + `", "sk-ant-xyz",`,
		`"ghp_YOUR_TOKEN_HERE", "AKIAZ` + "7Q2LX4RM7VB3NWT" + `"]`,
	}, "\n")
	cs := Candidates("index-x.js", []byte(page))
	got := lines(cs)
	want := []string{
		"1 anthropic-key sk-ant…: HIT",
		`2 anthropic-key sk-ant…: placeholder "…"`,
		`3 anthropic-key sk-ant…: placeholder "..."`,
		"3 anthropic-key sk-ant…: the prefix alone with no key after it",
		"4 github-pat ghp_00…: low entropy, 0.7 bits per byte below 3.0",
		"4 github-pat ghp_ab…: low entropy, 1.6 bits per byte below 3.0",
		"5 anthropic-key sk-ant…: HIT",
		"5 anthropic-key sk-ant…: 3 characters after the prefix, too short for a key",
		"6 aws-access-key AKIAZ7…: no secret key within 5 lines",
		`6 github-pat ghp_YO…: placeholder "your"`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, c := range cs {
		if (c.Dismissed == "") != (c.Fingerprint != "") {
			t.Errorf("a hit without a fingerprint or a dismissed one with one: %+v", c)
		}
	}
	if s := secscantest.Leaks(fmt.Sprint(cs)); s != "" {
		t.Errorf("a secret left the package: %s", s)
	}
	// Scan sees the same secrets as before: the placeholder is not one.
	if hits := Scan("index-x.js", []byte(`<input placeholder="sk-ant-…">`)); len(hits) != 0 {
		t.Errorf("Scan of a placeholder: %+v", hits)
	}
}

// A published page's home paths, addresses, emails and markers: each is masked, and the
// placeholder user, documentation and loopback addresses, versions, example domains and
// masked addresses are dismissed with the reason.
func TestPublic(t *testing.T) {
	page := strings.Join([]string{
		`cd /Users/you/src && ls /home/jdoe/.config`,
		`curl http://192.0.2.10:9090 http://127.0.0.1 http://10.1.2.3 http://8.8.4.4`,
		`"version": "1.2.3.4.5", "x": "300.1.1.1"`,
		`by j***@g***.com and jane.doe@acme-corp.io and a@example.com and git@github.com and react@18.2.0.js`,
		`<!-- private:start -->`,
	}, "\n")
	got := verdicts(Public([]byte(page)))
	want := map[string]string{
		"home-path /Users/you":         "a placeholder user",
		"home-path /home/***":          "HIT",
		"ipv4 192.x.x.x":               "a documentation address",
		"ipv4 127.x.x.x":               "a loopback address",
		"ipv4 10.x.x.x":                "HIT",
		"ipv4 8.x.x.x":                 "HIT",
		"ipv4 300.x.x.x":               "not an address: an octet above 255 or a leading zero",
		"email ***@g***.com":           "already masked",
		"email ***@***.io":             "HIT",
		"email ***@example.com":        "an example domain",
		"email ***@github.com":         "the user of a git remote",
		"email ***@18.2.0.js":          "a package version or an image size, not an address",
		"private-marker private:start": "HIT",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %q, want %q (all: %v)", k, got[k], v, got)
		}
	}
	for k := range got {
		if strings.Contains(k, "jdoe") || strings.Contains(k, "jane") || strings.Contains(k, "acme") || strings.Contains(k, "8.4.4") {
			t.Errorf("not masked: %s", k)
		}
	}
	// "1.2.3.4.5" is a version, not an address.
	for _, c := range Public([]byte(page)) {
		if c.Check == CheckIPv4 && c.Excerpt == "1.x.x.x" && c.Dismissed != "part of a longer dotted number, such as a version" {
			t.Errorf("a version as an address: %+v", c)
		}
	}
}

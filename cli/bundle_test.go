package cli

import (
	"strings"
	"testing"
)

func TestPublishSettingsNamesMissingR2Variables(t *testing.T) {
	base := map[string]string{
		envPublishEndpoint: "https://example.invalid", envPublishBucket: "bkt", envPublishKeyFile: "key-file-value",
	}
	cases := []struct {
		name    string
		set     map[string]string
		missing []string
	}{
		{"token only", map[string]string{envPublishAPIToken: "tok-secret-1"}, []string{envPublishAccountID, envPublishParentKey}},
		{"account only", map[string]string{envPublishAccountID: "acct-value-2"}, []string{envPublishAPIToken, envPublishParentKey}},
		{"parent only", map[string]string{envPublishParentKey: "parent-value-3"}, []string{envPublishAPIToken, envPublishAccountID}},
		{"token and account", map[string]string{envPublishAPIToken: "tok-secret-1", envPublishAccountID: "acct-value-2"}, []string{envPublishParentKey}},
		{"token and parent", map[string]string{envPublishAPIToken: "tok-secret-1", envPublishParentKey: "parent-value-3"}, []string{envPublishAccountID}},
	}
	for _, c := range cases {
		env := map[string]string{}
		for k, v := range base {
			env[k] = v
		}
		for k, v := range c.set {
			env[k] = v
		}
		temp, err := publishSettings(func(k string) string { return env[k] })
		if !temp || err == nil {
			t.Errorf("%s: temp=%v err=%v", c.name, temp, err)
			continue
		}
		for _, m := range c.missing {
			if !strings.Contains(err.Error(), m) {
				t.Errorf("%s: error %q does not name %s", c.name, err, m)
			}
		}
		for k, v := range env {
			if _, missing := c.set[k]; (missing || base[k] != "") && strings.Contains(err.Error(), v) {
				t.Errorf("%s: error %q holds the value of %s", c.name, err, k)
			}
		}
	}
	// All three set: no error, and the key pair is not asked for.
	env := map[string]string{envPublishAPIToken: "a", envPublishAccountID: "b", envPublishParentKey: "c"}
	for k, v := range base {
		env[k] = v
	}
	if temp, err := publishSettings(func(k string) string { return env[k] }); !temp || err != nil {
		t.Errorf("all three: temp=%v err=%v", temp, err)
	}
}

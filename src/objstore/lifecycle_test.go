package objstore

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestAbortRule(t *testing.T) {
	rule := func(enabled, prefix, age string) string {
		return `{"success":true,"result":{"rules":[{"id":"r","enabled":` + enabled + `,"conditions":{"prefix":"` + prefix +
			`"},"abortMultipartUploadsTransition":{"condition":{"maxAge":` + age + `,"type":"Age"}}}]}}`
	}
	for _, c := range []struct {
		name, body string
		status     int
		days       int
		err        string
	}{
		{"3 days", rule("true", "", "259200"), 200, 3, ""},
		{"rounds up", rule("true", "", "259201"), 200, 4, ""},
		{"disabled", rule("false", "", "259200"), 200, 0, ""},
		{"prefix only", rule("true", "tmp/", "259200"), 200, 0, ""},
		{"no rules", `{"success":true,"result":{"rules":[]}}`, 200, 0, ""},
		{"other rule only", `{"success":true,"result":{"rules":[{"enabled":true,"conditions":{"prefix":""},"deleteObjectsTransition":{"condition":{"maxAge":60,"type":"Age"}}}]}}`, 200, 0, ""},
		{"refused", `{"success":false,"errors":[{"message":"Authentication error"}]}`, 403, 0, "status 403 Authentication error"},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/accounts/acc/r2/buckets/lake/lifecycle" || r.Header.Get("Authorization") != "Bearer tok" {
					t.Errorf("request %s %s auth %q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
				}
				w.WriteHeader(c.status)
				_, _ = w.Write([]byte(c.body))
			}))
			defer srv.Close()
			days, err := AbortRule(t.Context(), LifecycleRequest{APIBase: srv.URL, APIToken: "tok", AccountID: "acc", Bucket: "lake"})
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) || strings.Contains(err.Error(), "tok\"") {
					t.Fatalf("err = %v, want %q", err, c.err)
				}
				return
			}
			if err != nil || days != c.days {
				t.Fatalf("days = %d, err = %v; want %d", days, err, c.days)
			}
		})
	}
}

// TestLifecycleFileExpiresProbeKeys keeps scripts/r2-lifecycle.json in step with the key prefix
// bundle probe writes (cli/bundle_probe.go passes "objects/"), and with AbortRule's bucket-wide rule.
func TestLifecycleFileExpiresProbeKeys(t *testing.T) {
	raw, err := os.ReadFile("../../scripts/r2-lifecycle.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Rules []struct {
			ID         string `json:"id"`
			Enabled    bool   `json:"enabled"`
			Conditions struct {
				Prefix string `json:"prefix"`
			} `json:"conditions"`
			Delete *struct {
				Condition struct {
					MaxAge int64  `json:"maxAge"`
					Type   string `json:"type"`
				} `json:"condition"`
			} `json:"deleteObjectsTransition"`
			Abort *struct{} `json:"abortMultipartUploadsTransition"`
		} `json:"rules"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	var abort, expire bool
	for _, r := range f.Rules {
		if !r.Enabled {
			continue
		}
		if r.Abort != nil && r.Conditions.Prefix == "" {
			abort = true
		}
		if r.Delete != nil && r.Conditions.Prefix == "objects/"+ProbeKeyPrefix &&
			r.Delete.Condition.Type == "Age" && r.Delete.Condition.MaxAge > 0 {
			expire = true
		}
	}
	if !abort || !expire {
		t.Errorf("r2-lifecycle.json: bucket-wide abort rule = %v, probe expiry rule = %v, want both", abort, expire)
	}
}

// The Cloudflare call sends the jurisdiction header only for a real jurisdiction, and a refusal
// names Cloudflare's error code and message but never the token.
func TestCloudflareCallJurisdictionAndRefusal(t *testing.T) {
	for _, tc := range []struct{ j, want string }{{"eu", "eu"}, {"", ""}, {"default", ""}} {
		var got string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got = r.Header.Get("cf-r2-jurisdiction")
			_, _ = w.Write([]byte(`{"success":true,"errors":[],"result":{}}`))
		}))
		var out struct{}
		err := cloudflareCall(context.Background(), nil, http.MethodGet, srv.URL, "t", tc.j, "/x", nil, &out)
		srv.Close()
		if err != nil || got != tc.want {
			t.Errorf("jurisdiction %q: header %q err %v, want header %q", tc.j, got, err, tc.want)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000,"message":"Authentication error"}]}`))
	}))
	defer srv.Close()
	var out struct{}
	err := cloudflareCall(context.Background(), nil, http.MethodGet, srv.URL, "tok-secret", "", "/x", nil, &out)
	if err == nil || !strings.Contains(err.Error(), "cloudflare error 10000") || strings.Contains(err.Error(), "tok-secret") {
		t.Errorf("error %v", err)
	}
}

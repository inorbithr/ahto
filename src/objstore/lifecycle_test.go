package objstore

import (
	"net/http"
	"net/http/httptest"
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

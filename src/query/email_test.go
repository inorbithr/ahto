package query_test

import (
	"testing"

	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/query/querytest"
)

// The email mask hides addresses but keeps the host and path of a URL whose userinfo is
// already redacted, the same in Go and in client SQL. The UI test of maskRows holds the
// same cases.
func TestHideEmails(t *testing.T) {
	e := querytest.Engine(t)
	for _, tc := range []struct{ in, want string }{
		{"https://***@example.com/r.git", "https://***@example.com/r.git"},
		{"https://x-access-token:***@example.com/r.git", "https://x-access-token:***@example.com/r.git"},
		{"mail a.b@example.com now", "mail " + query.HiddenEmail + " now"},
		{"git@github.com:o/r.git", query.HiddenEmail + ":o/r.git"},
		{"https://user@example.com/r.git", "https://" + query.HiddenEmail + "/r.git"},
		{"by 名前@example.jp", "by " + query.HiddenEmail},
	} {
		if got := query.HideEmails(tc.in); got != tc.want {
			t.Errorf("HideEmails(%q) = %q, want %q", tc.in, got, tc.want)
		}
		res, _, err := e.Select(t.Context(), "SELECT '"+tc.in+"' AS t", 1)
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Rows[0][0]; got != tc.want {
			t.Errorf("SQL of %q = %q, want %q", tc.in, got, tc.want)
		}
	}
}

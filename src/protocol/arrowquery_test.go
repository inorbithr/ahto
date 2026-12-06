package protocol

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow/array"
)

// ServeArrowQuery reads the SQL from ?sql= or the body, checks the limits as selectlimits
// does and hands the checked values to the selector; a bad one never reaches it.
func TestServeArrowQueryChecks(t *testing.T) {
	type got struct {
		sql  string
		rows int
		to   time.Duration
	}
	var seen []got
	sel := func(_ context.Context, sql string, rows int, to time.Duration) (array.RecordReader, func(), error) {
		seen = append(seen, got{sql, rows, to})
		return nil, nil, context.Canceled
	}
	for _, c := range []struct {
		method, target, body string
		code                 int
		want                 *got
	}{
		{"GET", "/q?sql=SELECT+1", "", 499, &got{"SELECT 1", 1000, 10 * time.Second}},
		{"POST", "/q?limit=5&timeout=2s", "SELECT 2", 499, &got{"SELECT 2", 5, 2 * time.Second}},
		{"GET", "/q?limit=100001", "", 400, nil},
		{"GET", "/q?limit=x", "", 400, nil},
		{"GET", "/q?timeout=1h", "", 400, nil},
		{"POST", "/q", strings.Repeat("a", 1<<20+1), 400, nil},
	} {
		seen = nil
		w := httptest.NewRecorder()
		ServeArrowQuery(w, httptest.NewRequestWithContext(t.Context(), c.method, c.target, strings.NewReader(c.body)), sel, nil)
		if c.want == nil {
			if w.Code != http.StatusBadRequest || seen != nil {
				t.Errorf("%s %.20s: code %d, selector %v", c.method, c.target, w.Code, seen)
			}
			continue
		}
		if len(seen) != 1 || seen[0] != *c.want {
			t.Errorf("%s %s: selector %v, want %v", c.method, c.target, seen, *c.want)
		}
	}
}

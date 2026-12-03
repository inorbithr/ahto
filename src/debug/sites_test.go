package debug

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
)

// postSites sends a site table to the receiver.
func postSites(t *testing.T, h http.Handler, body string) int {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://127.0.0.1/v1/sites", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

// TestProbeSites: a build's site table reaches the store through the receiver, a probe on
// a line with no site is refused with the reason, GetProbeSites lists the lines, and a
// build with no table is not checked.
func TestProbeSites(t *testing.T) {
	st := openStore(t)
	s := NewServer(st, nil, nil)
	ctx := t.Context()
	h := st.Handler()
	create := func(version string, line int32) error {
		_, err := s.CreateProbe(ctx, &debugv1.CreateProbeRequest{Service: "shop", Version: version, File: "internal/cart/total.go", Line: line, Kind: "snapshot"})
		return err
	}
	if err := create("v1", 99); err != nil {
		t.Fatalf("no table, no check: %v", err)
	}
	if c := postSites(t, h, `{"service":"shop","version":"v2","reset":true,"sites":[
	  {"file":"example.com/shop/internal/cart/total.go","line":10,"func":"Total","vars":["n","items.len"]},
	  {"file":"example.com/shop/internal/cart/total.go","line":12,"func":"Total"}]}`); c != http.StatusOK {
		t.Fatalf("post sites: %d", c)
	}
	if c := postSites(t, h, `{"service":"","sites":[]}`); c != http.StatusBadRequest {
		t.Errorf("bad table: %d", c)
	}
	if err := create("v2", 10); err != nil {
		t.Fatalf("a line with a site: %v", err)
	}
	err := create("v2", 11)
	if status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "nearest lines with a site are 10 and 12") {
		t.Fatalf("a line with no site: %v", err)
	}
	_, err = s.CreateProbe(ctx, &debugv1.CreateProbeRequest{Service: "shop", Version: "v2", File: "other.go", Line: 1, Kind: "snapshot"})
	if status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "no probe site in other.go") {
		t.Fatalf("a file with no site: %v", err)
	}
	got, err := s.GetProbeSites(ctx, &debugv1.GetProbeSitesRequest{Service: "shop", Version: "v2", File: "cart/total.go"})
	if err != nil || !got.GetKnown() || len(got.GetSites()) != 2 || got.GetSites()[0].GetLine() != 10 || got.GetSites()[0].GetVariables()[1] != "items.len" {
		t.Fatalf("sites: %v %v", got, err)
	}
	if _, err := s.GetProbeSites(ctx, &debugv1.GetProbeSitesRequest{Service: "shop", Version: "v2", File: "x.go"}); status.Code(err) != codes.NotFound {
		t.Errorf("unknown file: %v", err)
	}
	if got, err := s.GetProbeSites(ctx, &debugv1.GetProbeSitesRequest{Service: "shop", Version: "v1", File: "x.go"}); err != nil || got.GetKnown() {
		t.Errorf("no table: %v %v", got, err)
	}
	// A rebuild of the same version replaces the table.
	postSites(t, h, `{"service":"shop","version":"v2","reset":true,"sites":[{"file":"example.com/shop/internal/cart/total.go","line":20}]}`)
	if err := create("v2", 10); status.Code(err) != codes.InvalidArgument {
		t.Errorf("after rebuild: %v", err)
	}
}

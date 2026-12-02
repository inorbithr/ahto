package debug

import (
	"net/http"
	"net/http/httptest"
	"testing"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
)

// TestBuildCounts proves that ListTargets counts what each build sent, so a client can
// tell a build that ran clean from one that failed: v1.1.0 sent one trace with no error,
// v1.2.0 sent the failing trace of traceJSON and its crash.
func TestBuildCounts(t *testing.T) {
	st := openStore(t)
	hs := httptest.NewServer(st.Handler())
	t.Cleanup(hs.Close)

	clean := `{"resourceSpans":[{"resource":{"attributes":[
  {"key":"service.name","value":{"stringValue":"shop"}},
  {"key":"service.version","value":{"stringValue":"v1.1.0"}}]},
 "scopeSpans":[{"scope":{"name":"shop"},"spans":[
  {"traceId":"6b8efff798038103d269b633813fc60c","spanId":"aee19b7ec3c1b174","name":"GET /cart","kind":2,
   "startTimeUnixNano":"1764490000000000000","endTimeUnixNano":"1764490000250000000"}]}]}]}`
	for _, body := range []string{clean, traceJSON} {
		if code, out := post(t, hs.URL+"/v1/traces", "application/json", []byte(body), false); code != http.StatusOK {
			t.Fatalf("traces: %d %s", code, out)
		}
	}

	s := NewServer(st, nil, lake{files: []string{"internal/cart/total.go", "internal/cart/cart.go"}})
	tg, err := s.ListTargets(t.Context(), &debugv1.ListTargetsRequest{})
	if err != nil || len(tg.GetTargets()) != 1 {
		t.Fatalf("targets: %v %v", tg, err)
	}
	shop := tg.GetTargets()[0]
	if shop.GetTraces() != 2 || shop.GetErrors() != 1 || shop.GetCrashes() != 1 {
		t.Fatalf("service totals %v", shop)
	}
	by := map[string]*debugv1.Build{}
	for _, b := range shop.GetBuilds() {
		by[b.GetVersion()] = b
	}
	if b := by["v1.1.0"]; b == nil || b.GetTraces() != 1 || b.GetErrors() != 0 || b.GetCrashes() != 0 || b.GetLogs() != 0 {
		t.Fatalf("clean build %v", b)
	}
	if b := by["v1.2.0"]; b == nil || b.GetTraces() != 1 || b.GetErrors() != 1 || b.GetCrashes() != 1 {
		t.Fatalf("failing build %v", b)
	}
}

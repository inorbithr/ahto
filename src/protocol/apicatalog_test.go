package protocol

import (
	"encoding/json"
	"flag"
	"os"
	"slices"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite ui/app/src/api-catalog.json from the protos")

// catalogFile is the list the explorer's page for crawlers is built from. `mise run proto` rewrites it
// (go test ./src/protocol -run TestAPICatalog -update); this test fails when it is stale.
const catalogFile = "../../ui/app/src/api-catalog.json"

func TestAPICatalog(t *testing.T) {
	want, err := CatalogJSON()
	if err != nil {
		t.Fatal(err)
	}
	if *update {
		if err := os.WriteFile(catalogFile, want, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(catalogFile)
	if err != nil || string(got) != string(want) {
		t.Fatalf("%s is stale (%v): run `mise run proto`", catalogFile, err)
	}
}

// A gateway with nothing but the base service still documents every method, and marks what it does not serve.
func TestOpenAPIListsEveryMethod(t *testing.T) {
	_, url := serveWith(t, Settings{}, Options{})
	_, body := do(t, "GET", url+"/openapi.json", "")
	var doc struct {
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
			Served      *bool  `json:"x-served"`
			Reason      string `json:"x-reason"`
		}
	}
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatal(err)
	}
	ids, off := map[string]bool{}, 0
	for _, item := range doc.Paths {
		for _, op := range item {
			ids[op.OperationID] = true
			if op.Served != nil {
				off++
				if *op.Served || op.Reason == "" {
					t.Errorf("%s: served %v, reason %q", op.OperationID, *op.Served, op.Reason)
				}
			}
		}
	}
	want := 0
	for _, o := range catalogRpcs() {
		want += len(o.Bindings)
	}
	if len(ids) != want || off == 0 {
		t.Errorf("operations %d, want %d; unserved %d", len(ids), want, off)
	}
	for _, id := range []string{"identity.IdentityService.VerifySignIn", "source.SourceService.RunQuery"} {
		if !ids[id] {
			t.Errorf("%s is not documented", id)
		}
	}
	if !slices.ContainsFunc(Catalog(), func(o CatalogOp) bool { return strings.HasPrefix(o.Path, "/v1/") }) {
		t.Error("the catalog has no route")
	}
}

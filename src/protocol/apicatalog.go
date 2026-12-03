package protocol

import (
	"encoding/json"
	"strings"
)

// CatalogOp is one REST route of ahto's own protos as the API explorer's page for crawlers lists it
// (ui/app/src/seo.ts): no schemas, only what a reader of the plain HTML needs.
type CatalogOp struct {
	// Tag is the backend: "source".
	Tag string `json:"tag"`
	// Name is the rpc's method: "RunQuery".
	Name   string `json:"name"`
	Method string `json:"method"`
	// Path is the route without the REST mount: "/v1/source/query".
	Path string `json:"path"`
	// Description is the rpc's comment in the proto file.
	Description string `json:"description,omitempty"`
	Stream      bool   `json:"stream,omitempty"`
	// Secret is Secret(rpc): the call log keeps no text of it (the Debugger reads this, not a list of its own).
	Secret bool `json:"secret,omitempty"`
}

// Catalog lists every REST route of ahto's own protos, the same methods OpenAPI documents, in the
// order the explorer shows them (by backend, then path, then verb).
func Catalog() []CatalogOp {
	var out []CatalogOp
	for _, rpc := range catalogRpcs() {
		for _, b := range rpc.Bindings {
			out = append(out, CatalogOp{
				Tag: rpc.Backend, Name: string(rpc.Method.Name()), Method: strings.ToUpper(b.Verb),
				Path: restPath("", b), Description: rpc.Comment, Stream: rpc.Streaming(), Secret: Secret(rpc),
			})
		}
	}
	return out
}

// CatalogJSON is Catalog as the checked-in file ui/app/src/api-catalog.json holds it.
func CatalogJSON() ([]byte, error) {
	b, err := json.MarshalIndent(Catalog(), "", "  ")
	return append(b, '\n'), err
}

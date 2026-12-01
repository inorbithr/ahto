package decide

import (
	"context"
	"net/http"
	"strings"
)

// LocalProvider asks the sidecar on this machine: POST /v1/decide with the wire of
// wire.go. Nothing leaves the machine.
type LocalProvider struct {
	baseURL string
	client  *http.Client
}

// NewLocal is the local provider for the sidecar at baseURL (decide.base_url).
func NewLocal(baseURL string) *LocalProvider {
	return &LocalProvider{baseURL: strings.TrimRight(baseURL, "/"), client: &http.Client{CheckRedirect: noRedirect}}
}

// Name is Local.
func (*LocalProvider) Name() string { return Local }

// Decide asks the sidecar.
func (p *LocalProvider) Decide(ctx context.Context, r Request) (Result, error) {
	var w wireResponse
	if err := postJSON(ctx, p.client, p.baseURL+"/v1/decide", "", newWireRequest(r), &w); err != nil {
		return Result{}, err
	}
	res, err := w.result(r)
	if res.Model == "" {
		res.Model = Local
	}
	return res, err
}

package objstore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// CloudflareAPI is the base URL of the Cloudflare API.
const CloudflareAPI = "https://api.cloudflare.com/client/v4"

// TempRequest asks R2 for credentials that expire and reach only part of a bucket. The API is
// POST /accounts/{account}/r2/temp-access-credentials (Cloudflare R2 docs, fetched 2026-12-03).
type TempRequest struct {
	// APIBase is the Cloudflare API URL; empty is CloudflareAPI.
	APIBase string
	// APIToken is a Cloudflare API token allowed to create temporary credentials. It is sent
	// as a bearer token and never returned or put in an error.
	APIToken  string
	AccountID string
	// ParentAccessKeyID is the access key id of the R2 token the new credentials derive from;
	// they can never exceed its rights.
	ParentAccessKeyID string
	Bucket            string
	// Prefixes limit the credentials to keys that start with one of them.
	Prefixes []string
	// TTL is how long the credentials live; the API allows up to 7 days.
	TTL  time.Duration
	HTTP *http.Client
}

// TempCredentials exchanges the request for object-read-write credentials scoped to one
// bucket and the given prefixes, with a session token.
func TempCredentials(ctx context.Context, r TempRequest) (Credentials, error) {
	if r.APIToken == "" || r.AccountID == "" || r.ParentAccessKeyID == "" || r.Bucket == "" || len(r.Prefixes) == 0 {
		return Credentials{}, errors.New("objstore: api token, account id, parent key id, bucket and prefixes are required")
	}
	ttl := int64(r.TTL / time.Second)
	if ttl < 1 || ttl > 604800 {
		return Credentials{}, errors.New("objstore: ttl must be 1 second to 7 days")
	}
	base := r.APIBase
	if base == "" {
		base = CloudflareAPI
	}
	body, _ := json.Marshal(map[string]any{
		"bucket": r.Bucket, "parentAccessKeyId": r.ParentAccessKeyID,
		"permission": "object-read-write", "ttlSeconds": ttl, "prefixes": r.Prefixes,
	})
	u := base + "/accounts/" + url.PathEscape(r.AccountID) + "/r2/temp-access-credentials"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return Credentials{}, errors.New("objstore: bad temporary credentials request")
	}
	req.Header.Set("Authorization", "Bearer "+r.APIToken)
	req.Header.Set("Content-Type", "application/json")
	hc := r.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return Credentials{}, ctx.Err()
		}
		return Credentials{}, fmt.Errorf("objstore: temporary credentials: %w", errors.Unwrap(err))
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	var out struct {
		Success bool `json:"success"`
		Errors  []struct {
			Message string `json:"message"`
		} `json:"errors"`
		Result struct {
			AccessKeyID     string `json:"accessKeyId"`
			SecretAccessKey string `json:"secretAccessKey"`
			SessionToken    string `json:"sessionToken"`
		} `json:"result"`
	}
	badJSON := json.Unmarshal(raw, &out) != nil
	if resp.StatusCode/100 != 2 || badJSON || !out.Success {
		msg := ""
		if len(out.Errors) > 0 {
			msg = " " + out.Errors[0].Message
		}
		return Credentials{}, fmt.Errorf("objstore: temporary credentials refused: status %d%s", resp.StatusCode, msg)
	}
	c := Credentials{AccessKeyID: out.Result.AccessKeyID, SecretAccessKey: out.Result.SecretAccessKey, SessionToken: out.Result.SessionToken}
	if c.AccessKeyID == "" || c.SecretAccessKey == "" || c.SessionToken == "" {
		return Credentials{}, errors.New("objstore: temporary credentials answer was incomplete")
	}
	return c, nil
}

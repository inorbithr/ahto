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
)

// CloudflareAPI is the base URL of the Cloudflare API.
const CloudflareAPI = "https://api.cloudflare.com/client/v4"

// MaxAbortDays is the most days an incomplete multipart upload may stay before a lifecycle
// rule counts as "a few days". R2 already aborts them after 7 days by default
// (developers.cloudflare.com/r2/buckets/object-lifecycles, read 2026-12-03); the rule in
// scripts/r2-lifecycle.json shortens that to 3.
const MaxAbortDays = 7

// LifecycleRequest reads a bucket's lifecycle rules through the Cloudflare API, with
// GET /accounts/{account}/r2/buckets/{bucket}/lifecycle. The S3 API cannot be used: the
// temporary credentials publish signs with may not read bucket settings. The API token needs
// the permission to read bucket settings. The API reference lists no permission for this
// call (read 2026-12-03); setting rules needs Workers R2 Storage Write (R2 docs, same date),
// so a token with that permission is the safe choice. A refusal shows up as a warning.
type LifecycleRequest struct {
	// APIBase is the Cloudflare API URL; empty is CloudflareAPI.
	APIBase   string
	APIToken  string
	AccountID string
	Bucket    string
	// Jurisdiction is the bucket's jurisdiction, as the cf-r2-jurisdiction header: eu, us, fedramp, fedramp-high; empty or default sends none.
	Jurisdiction string
	HTTP         *http.Client
}

// AbortRule returns the days after which the first enabled, bucket-wide rule aborts
// incomplete multipart uploads, or 0 when no rule does.
func AbortRule(ctx context.Context, r LifecycleRequest) (days int, err error) {
	if r.APIToken == "" || r.AccountID == "" || r.Bucket == "" {
		return 0, errors.New("objstore: api token, account id and bucket are required")
	}
	var out struct {
		Rules []struct {
			Enabled    bool `json:"enabled"`
			Conditions struct {
				Prefix string `json:"prefix"`
			} `json:"conditions"`
			Abort *struct {
				Condition struct {
					MaxAge int64 `json:"maxAge"`
				} `json:"condition"`
			} `json:"abortMultipartUploadsTransition"`
		} `json:"rules"`
	}
	path := "/accounts/" + url.PathEscape(r.AccountID) + "/r2/buckets/" + url.PathEscape(r.Bucket) + "/lifecycle"
	if err := cloudflareCall(ctx, r.HTTP, http.MethodGet, r.APIBase, r.APIToken, r.Jurisdiction, path, nil, &out); err != nil {
		return 0, fmt.Errorf("objstore: bucket lifecycle: %w", err)
	}
	for _, rule := range out.Rules {
		if rule.Enabled && rule.Conditions.Prefix == "" && rule.Abort != nil && rule.Abort.Condition.MaxAge > 0 {
			return int((rule.Abort.Condition.MaxAge + 86399) / 86400), nil
		}
	}
	return 0, nil
}

// cloudflareCall is the one Cloudflare API round trip: it sends the bearer token, reads the
// {success, errors, result} envelope and decodes result into out. An empty base is
// CloudflareAPI and a nil hc is http.DefaultClient. A jurisdiction other than "" or "default"
// is sent as cf-r2-jurisdiction. The token never appears in an error; Cloudflare's error code
// and message do.
func cloudflareCall(ctx context.Context, hc *http.Client, method, base, token, jurisdiction, path string, body []byte, out any) error {
	if base == "" {
		base = CloudflareAPI
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, bytes.NewReader(body))
	if err != nil {
		return errors.New("bad request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if jurisdiction != "" && jurisdiction != "default" {
		req.Header.Set("cf-r2-jurisdiction", jurisdiction)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.Unwrap(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	var env struct {
		Success bool `json:"success"`
		Errors  []struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
		Result json.RawMessage `json:"result"`
	}
	badJSON := json.Unmarshal(raw, &env) != nil
	if resp.StatusCode/100 != 2 || badJSON || !env.Success {
		msg := ""
		if len(env.Errors) > 0 {
			msg = " " + env.Errors[0].Message
			if c := env.Errors[0].Code; c != 0 {
				msg = fmt.Sprintf(" (cloudflare error %d)%s", c, msg)
			}
		}
		return fmt.Errorf("refused: status %d%s", resp.StatusCode, msg)
	}
	if err := json.Unmarshal(env.Result, out); err != nil {
		return errors.New("answer was not understood")
	}
	return nil
}

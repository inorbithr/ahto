package objstore

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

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
	// Jurisdiction is the bucket's jurisdiction, as in TempRequest.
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

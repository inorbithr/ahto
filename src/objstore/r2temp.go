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
	"sync"
	"time"
)

// CloudflareAPI is the base URL of the Cloudflare API.
const CloudflareAPI = "https://api.cloudflare.com/client/v4"

// publishActions is every S3 action publishing needs, and nothing else: no delete, no copy,
// no listing of objects. The names are the ones the API accepts (fetched 2026-12-03).
var publishActions = []string{
	"HeadObject", "GetObject", "PutObject",
	"CreateMultipartUpload", "UploadPart", "CompleteMultipartUpload", "AbortMultipartUpload",
	"ListParts", "ListMultipartUploads",
}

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

// TempCredentials exchanges the request for credentials limited to publishActions, one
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
		"actions": publishActions, "ttlSeconds": ttl, "prefixes": r.Prefixes,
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

// TempSource hands out temporary credentials and fetches new ones a few minutes before the
// old ones expire, so an upload that outlives one TTL keeps signing with valid credentials.
// If a renewal fails it keeps the old credentials, remembers the error (Err) and waits
// Backoff before it asks again, so a failing exchange does not hold up every request. It is
// safe for concurrent use.
type TempSource struct {
	Request TempRequest
	// Ctx bounds each fetch; nil is context.Background.
	Ctx context.Context
	// Now is the clock; nil is time.Now. Give the Client the same clock.
	Now func() time.Time
	// Margin is how long before expiry to renew; 0 is 5 minutes.
	Margin time.Duration
	// Backoff is how long to wait after a failed renewal; 0 is 30 seconds.
	Backoff time.Duration

	mu      sync.Mutex
	creds   Credentials
	expires time.Time
	err     error
	retryAt time.Time
}

// Err is the error of the last renewal, or nil when it worked.
func (s *TempSource) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// Wrap adds the renewal failure, if any, to err, so a refused request says why.
func (s *TempSource) Wrap(err error) error {
	if err == nil {
		return nil
	}
	if re := s.Err(); re != nil {
		return fmt.Errorf("%w (credential renewal failed: %w)", err, re)
	}
	return err
}

func (s *TempSource) clock() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// refresh fetches new credentials; the caller holds mu.
func (s *TempSource) refresh() error {
	ctx := s.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	at := s.clock()
	c, err := TempCredentials(ctx, s.Request)
	s.err = err
	if err != nil {
		b := s.Backoff
		if b == 0 {
			b = 30 * time.Second
		}
		s.retryAt = at.Add(b)
		return err
	}
	s.creds, s.expires = c, at.Add(s.Request.TTL)
	return nil
}

// Start fetches the first credentials, so a refused exchange is an error before any upload.
func (s *TempSource) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refresh()
}

// Get returns credentials that are valid now, renewing them when they are near expiry.
func (s *TempSource) Get() Credentials {
	s.mu.Lock()
	defer s.mu.Unlock()
	margin := s.Margin
	if margin == 0 {
		margin = 5 * time.Minute
	}
	now := s.clock()
	if (s.creds.SessionToken == "" || !now.Add(margin).Before(s.expires)) && (s.err == nil || !now.Before(s.retryAt)) {
		_ = s.refresh() // the error is kept in s.err for Err and Wrap
	}
	return s.creds
}

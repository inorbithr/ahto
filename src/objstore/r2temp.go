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
	// Jurisdiction is the bucket's jurisdiction ("eu", "us", "fedramp", "fedramp-high"); it is
	// sent as cf-r2-jurisdiction. Empty or "default" sends nothing, the old behaviour. The
	// API looks the bucket up in the default jurisdiction without it (Cloudflare R2 API,
	// temporary credentials, read 2026-12-08). The S3 endpoint must match
	// (https://<account>.eu.r2.cloudflarestorage.com for eu).
	Jurisdiction string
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
	body, _ := json.Marshal(map[string]any{
		"bucket": r.Bucket, "parentAccessKeyId": r.ParentAccessKeyID,
		"actions": publishActions, "ttlSeconds": ttl, "prefixes": r.Prefixes,
	})
	var out struct {
		AccessKeyID     string `json:"accessKeyId"`
		SecretAccessKey string `json:"secretAccessKey"`
		SessionToken    string `json:"sessionToken"`
	}
	if err := cloudflareCall(ctx, r.HTTP, http.MethodPost, r.APIBase, r.APIToken,
		r.Jurisdiction, "/accounts/"+url.PathEscape(r.AccountID)+"/r2/temp-access-credentials", body, &out); err != nil {
		return Credentials{}, fmt.Errorf("objstore: temporary credentials: %w", err)
	}
	c := Credentials{AccessKeyID: out.AccessKeyID, SecretAccessKey: out.SecretAccessKey, SessionToken: out.SessionToken}
	if c.AccessKeyID == "" || c.SecretAccessKey == "" || c.SessionToken == "" {
		return Credentials{}, errors.New("objstore: temporary credentials answer was incomplete")
	}
	return c, nil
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

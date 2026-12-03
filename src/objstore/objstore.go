// Package objstore is the smallest S3-compatible client ahto needs to publish crawl bundles
// (atlas/rfc/0044): HEAD and PUT of one object, signed with AWS Signature V4, path-style, so
// it speaks to Cloudflare R2, MinIO and S3 alike. It is stdlib only on purpose: the SDKs pull
// in dozens of modules for two verbs. It never logs, and no error it returns carries a
// header, so a credential cannot reach an output through it.
package objstore

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/internal/digest"
	"github.com/inorbithr/ahto/src/internal/tick"
)

// MaxPut is the largest object one PUT may carry (S3 and R2 allow 5 GiB per request). Put
// sends anything above Client.MultipartThreshold (64 MiB by default) as a multipart upload
// instead, so MaxPut is only the ceiling of the single-request path.
const MaxPut = 5 << 30

// Credentials are an access key pair. The zero value is not usable.
type Credentials struct {
	AccessKeyID     string
	SecretAccessKey string
	// SessionToken is set for temporary credentials (R2 temp-access-credentials). It is sent
	// as x-amz-security-token and signed with the other headers.
	SessionToken string
}

// Client talks to one bucket.
type Client struct {
	// Endpoint is the S3 API URL, for example https://<account>.r2.cloudflarestorage.com.
	Endpoint string
	Bucket   string
	// Region is "auto" for R2.
	Region string
	Creds  Credentials
	// Source, when set, is asked for the credentials of every request, so short-lived ones
	// can be renewed during a long upload; Creds is then ignored. It must not block long.
	Source func() Credentials
	HTTP   *http.Client
	// Attempts is how many times a request that failed in transit or with a 5xx or 429 is
	// tried; 0 is 3. Sleep waits between tries; nil is time.Sleep.
	Attempts int
	Sleep    func(time.Duration)
	// Now is the signing clock; nil is time.Now.
	Now func() time.Time
	// PartSize is the multipart part size; 0 is 64 MiB. MultipartThreshold is the size above
	// which Put goes multipart; 0 is one part. See multipart.go.
	PartSize           int64
	MultipartThreshold int64
}

// PutOptions are the headers of a PUT.
type PutOptions struct {
	ContentType  string
	CacheControl string
	// IfAbsent sends If-None-Match: *, so an object that exists is left alone (R2 and S3
	// answer 412, which Put reports as ErrExists).
	IfAbsent bool
}

// ErrExists is what Put returns for an IfAbsent write that found the object already there.
var ErrExists = errors.New("objstore: the object already exists")

// Error is a refused request: the status and the start of the body, never a header.
type Error struct {
	Op     string
	Key    string
	Status int
	Body   string
}

func (e *Error) Error() string {
	return fmt.Sprintf("objstore: %s %s: status %d %s", e.Op, strings.ReplaceAll(e.Key, querySep, "?"), e.Status, e.Body)
}

func (c *Client) validate() error {
	switch {
	case c.Endpoint == "" || c.Bucket == "":
		return errors.New("objstore: endpoint and bucket are required")
	case c.Source == nil && (c.Creds.AccessKeyID == "" || c.Creds.SecretAccessKey == ""):
		return errors.New("objstore: access key id and secret are required")
	}
	return nil
}

// Head reports whether the object exists and its size.
func (c *Client) Head(ctx context.Context, key string) (exists bool, size int64, err error) {
	if err := c.validate(); err != nil {
		return false, 0, err
	}
	resp, err := c.do(ctx, "HEAD", key, nil, "", nil)
	if err != nil {
		return false, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return false, 0, nil
	case resp.StatusCode/100 == 2:
		return true, resp.ContentLength, nil
	}
	return false, 0, &Error{Op: "HEAD", Key: key, Status: resp.StatusCode}
}

// Sum streams the object and returns its hex sha256 and size; found is false when the key is
// not there. It is how a caller checks that an immutable object already stored (Put answered
// ErrExists) holds the bytes it meant to upload.
func (c *Client) Sum(ctx context.Context, key string) (sha256hex string, size int64, found bool, err error) {
	if err := c.validate(); err != nil {
		return "", 0, false, err
	}
	resp, err := c.do(ctx, "GET", key, nil, "", nil)
	if err != nil {
		return "", 0, false, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return "", 0, false, nil
	case resp.StatusCode/100 == 2:
		sum, n, err := digest.Reader(resp.Body)
		return sum, n, err == nil, err
	}
	return "", 0, false, &Error{Op: "GET", Key: key, Status: resp.StatusCode, Body: snippet(resp.Body)}
}

// Delete removes the object. A key that is not there is not an error (S3 answers 204).
func (c *Client) Delete(ctx context.Context, key string) error {
	if err := c.validate(); err != nil {
		return err
	}
	resp, err := c.do(ctx, "DELETE", key, nil, "", nil)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 == 2 || resp.StatusCode == http.StatusNotFound {
		return nil
	}
	return &Error{Op: "DELETE", Key: key, Status: resp.StatusCode, Body: snippet(resp.Body)}
}

// Put uploads size bytes from open(), which is called again for every try. sha256hex is the
// hex sha256 of those bytes: it is signed into the request, and the server refuses a body
// that does not match, so a file that changed after it was hashed is never stored.
func (c *Client) Put(ctx context.Context, key string, size int64, sha256hex string, open func() (io.ReadCloser, error), o PutOptions) error {
	if err := c.validate(); err != nil {
		return err
	}
	if size > c.multipartThreshold() {
		return c.putMultipart(ctx, key, size, sha256hex, open, o)
	}
	h := http.Header{}
	if o.ContentType != "" {
		h.Set("Content-Type", o.ContentType)
	}
	if o.CacheControl != "" {
		h.Set("Cache-Control", o.CacheControl)
	}
	if o.IfAbsent {
		h.Set("If-None-Match", "*")
	}
	resp, err := c.do(ctx, "PUT", key, h, sha256hex, open, size)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusPreconditionFailed && o.IfAbsent:
		return ErrExists
	case resp.StatusCode/100 == 2:
		return nil
	}
	return &Error{Op: "PUT", Key: key, Status: resp.StatusCode, Body: snippet(resp.Body)}
}

func snippet(r io.Reader) string {
	b, _ := io.ReadAll(io.LimitReader(r, 200))
	return strings.Join(strings.Fields(string(b)), " ")
}

// defaultHTTP is the client when Client.HTTP is nil. The timeout bounds one whole request,
// body included, so a stalled connection cannot hang a publish; 5 GiB at 1 MiB/s fits.
var defaultHTTP = &http.Client{Timeout: 2 * time.Hour}

// do sends one signed request, trying again on a transport error, 5xx or 429.
func (c *Client) do(ctx context.Context, method, key string, h http.Header, payloadHash string, open func() (io.ReadCloser, error), size ...int64) (*http.Response, error) {
	attempts, sleep, hc := c.Attempts, c.Sleep, c.HTTP
	if attempts <= 0 {
		attempts = 3
	}
	if hc == nil {
		hc = defaultHTTP
	}
	if payloadHash == "" {
		payloadHash = emptySHA256
	}
	var last error
	for try := 1; try <= attempts; try++ {
		if try > 1 {
			d := time.Duration(try-1) * 250 * time.Millisecond
			if sleep != nil {
				sleep(d)
			} else if err := tick.Sleep(ctx, d); err != nil {
				return nil, err
			}
		}
		var body io.ReadCloser
		if open != nil {
			var err error
			if body, err = open(); err != nil {
				return nil, err
			}
		}
		u := c.objectURL(key)
		req, err := http.NewRequestWithContext(ctx, method, u, body)
		if err != nil {
			return nil, fmt.Errorf("objstore: %s %s: bad request", method, key)
		}
		if body != nil && len(size) > 0 {
			req.ContentLength = size[0]
		}
		for k, v := range h {
			req.Header[k] = v
		}
		c.sign(req, payloadHash)
		resp, err := hc.Do(req)
		if err != nil {
			// url.Error holds the URL only, not a header; the key is not a secret.
			last = fmt.Errorf("objstore: %s %s: %w", method, key, errors.Unwrap(err))
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}
		if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
			last = &Error{Op: method, Key: key, Status: resp.StatusCode, Body: snippet(resp.Body)}
			_ = resp.Body.Close()
			continue
		}
		return resp, nil
	}
	return nil, last
}

const emptySHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

func (c *Client) objectURL(key string) string {
	key, q, hasQ := strings.Cut(key, querySep)
	u := strings.TrimRight(c.Endpoint, "/") + "/" + escape(c.Bucket)
	if key != "" {
		u += "/" + escapePath(key)
	}
	if hasQ && q != "" {
		u += "?" + q
	}
	return u
}

// escape percent-encodes everything but the RFC 3986 unreserved characters, as S3 signing wants.
func escape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || strings.IndexByte("-._~", ch) >= 0 {
			b.WriteByte(ch)
		} else {
			fmt.Fprintf(&b, "%%%02X", ch)
		}
	}
	return b.String()
}

func escapePath(key string) string {
	parts := strings.Split(key, "/")
	for i, p := range parts {
		parts[i] = escape(p)
	}
	return strings.Join(parts, "/")
}

// sign adds the Signature V4 headers to req: host, x-amz-date, x-amz-content-sha256 and
// every header already set are signed.
func (c *Client) sign(req *http.Request, payloadHash string) {
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	t := now().UTC()
	req.Header.Set("X-Amz-Date", t.Format("20060102T150405Z"))
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	creds := c.Creds
	if c.Source != nil {
		creds = c.Source()
	}
	if creds.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", creds.SessionToken)
	}
	region := c.Region
	if region == "" {
		region = "auto"
	}
	req.Header.Set("Authorization", Authorization(creds, region, "s3", req.Method, req.URL, req.Header, payloadHash, t))
}

// Authorization is the Authorization header of a Signature V4 request. Every header in h
// is signed with host; callers set x-amz-date and x-amz-content-sha256 first.
func Authorization(cr Credentials, region, service, method string, u *url.URL, h http.Header, payloadHash string, t time.Time) string {
	names := []string{"host"}
	vals := map[string]string{"host": u.Host}
	for k, v := range h {
		lk := strings.ToLower(k)
		if lk == "authorization" {
			continue
		}
		names = append(names, lk)
		vals[lk] = strings.Join(strings.Fields(strings.Join(v, ",")), " ")
	}
	sort.Strings(names)
	var canon strings.Builder
	for _, n := range names {
		canon.WriteString(n + ":" + vals[n] + "\n")
	}
	signed := strings.Join(names, ";")
	creq := strings.Join([]string{method, u.EscapedPath(), u.RawQuery, canon.String(), signed, payloadHash}, "\n")
	day := t.Format("20060102")
	scope := day + "/" + region + "/" + service + "/aws4_request"
	sts := "AWS4-HMAC-SHA256\n" + t.Format("20060102T150405Z") + "\n" + scope + "\n" + hexSum(creq)
	k := hmacSHA([]byte("AWS4"+cr.SecretAccessKey), day)
	k = hmacSHA(k, region)
	k = hmacSHA(k, service)
	k = hmacSHA(k, "aws4_request")
	sig := hex.EncodeToString(hmacSHA(k, sts))
	return "AWS4-HMAC-SHA256 Credential=" + cr.AccessKeyID + "/" + scope + ", SignedHeaders=" + signed + ", Signature=" + sig
}

func hmacSHA(key []byte, s string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(s))
	return m.Sum(nil)
}

func hexSum(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

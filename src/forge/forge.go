// Package forge reads the review that landed a commit from the forge that hosts it: the
// GitHub pull request, or the Gerrit change named by the commit's Reviewed-on trailer.
// It also reads where pull requests stand (PullStates). It writes nothing, decodes no email
// field, and is the one place ahto asks GitHub's REST API for JSON (the update check in src/base uses GetJSON too).
package forge

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/internal/redirect"
	"github.com/inorbithr/ahto/src/internal/words"
)

// GitHubAPI is GitHub's REST API.
const GitHubAPI = "https://api.github.com"

// maxBody caps one answer read from a forge.
const maxBody = 32 << 20

// timeout bounds one request when the Client has no http.Client of its own.
const timeout = 20 * time.Second

var (
	// ErrNotFound is a 404: the object does not exist or is not public.
	ErrNotFound = errors.New("not found")
	// ErrRateLimited is GitHub's rate limit for anonymous or token calls.
	ErrRateLimited = errors.New("rate limited")
)

// pinned is client with the shared redirect rule: a request is never followed to another
// host, so the token goes to the host it was built for and nowhere else.
func pinned(client *http.Client) *http.Client { return redirect.Policy{}.Client(client) }

// Review is a pull request or a change, with its people named and never their emails.
type Review struct {
	// Kind is "github_pr" or "gerrit_change".
	Kind   string
	Number int64
	URL    string
	Title  string
	// State is "open", "merged", "closed" or "abandoned".
	State     string
	Author    string
	Reviewers []Reviewer
	Messages  []Message
	Comments  []Comment
}

// Reviewer is one verdict: GitHub's latest review state of a person ("approved",
// "changes_requested", "commented"), or one Gerrit label vote ("Code-Review+2").
type Reviewer struct{ Name, Verdict string }

// Message is a conversation entry: the description, a comment or a review summary.
type Message struct {
	Author string
	Time   time.Time
	Body   string
}

// Comment is an inline comment on a line of a file; Side is "old" or "new".
type Comment struct {
	Author string
	Time   time.Time
	Path   string
	Line   int
	Side   string
	Body   string
}

// Client asks the forges. The zero value asks the public endpoints with a token from
// GH_TOKEN or GITHUB_TOKEN when one is set.
type Client struct {
	HTTP *http.Client
	// GitHubAPI overrides GitHubAPI (tests).
	GitHubAPI string
	// GitHubToken is sent to GitHub only; empty asks Token, or, when that is nil, reads
	// GH_TOKEN, then GITHUB_TOKEN.
	GitHubToken string
	// Token finds the GitHub token when GitHubToken is empty: the node gives it the one
	// resolver of its logins (settings, then the machine's logins, gh included). It is asked
	// for each request, so it should remember its answer. Nil leaves GH_TOKEN and GITHUB_TOKEN.
	Token func(ctx context.Context) string
	// GerritBase maps a Gerrit host to its base URL (tests); nil means https://<host>.
	GerritBase func(host string) string
}

// Find returns the review that landed commit sha of the repository named name (host/path,
// such as github.com/golang/go), whose commit message is message. A Gerrit trailer wins
// over GitHub. It returns nil and no error when there is none.
func (c *Client) Find(ctx context.Context, name, sha, message string) (*Review, error) {
	if ref, ok := reviewedOn(message); ok {
		return c.gerrit(ctx, ref)
	}
	if owner, repo, ok := GitHubRepo(name); ok {
		return c.github(ctx, owner, repo, sha, message)
	}
	return nil, nil
}

func (c *Client) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: timeout}
}

// Secret is a token or a client secret. It prints as *** however it is formatted or
// encoded, so one that reaches a log line, an error or a JSON document by mistake does not
// leak; Reveal is the only way to the text, and the code that puts it on a request is the
// only caller. The sign-in providers (src/identity/provider) hold theirs in this type.
type Secret string

func (Secret) String() string               { return "***" }
func (Secret) GoString() string             { return "forge.Secret(***)" }
func (Secret) Format(f fmt.State, _ rune)   { _, _ = io.WriteString(f, "***") }
func (Secret) MarshalJSON() ([]byte, error) { return []byte(`"***"`), nil }
func (Secret) MarshalText() ([]byte, error) { return []byte("***"), nil }

// Reveal is the text of the secret.
func (s Secret) Reveal() string { return string(s) }

func (c *Client) token(ctx context.Context) Secret {
	switch {
	case c.GitHubToken != "":
		return Secret(c.GitHubToken)
	case c.Token != nil:
		return Secret(c.Token(ctx))
	}
	if t := os.Getenv("GH_TOKEN"); t != "" {
		return Secret(t)
	}
	return Secret(os.Getenv("GITHUB_TOKEN"))
}

// get is GetJSON with this client's http client and token.
func (c *Client) get(ctx context.Context, url string, v any) (string, error) {
	return GetJSON(ctx, c.client(), url, c.token(ctx).Reveal(), v)
}

// GetJSON GETs url into v with GitHub's JSON headers; a non-empty token goes in the
// Authorization header. It returns the next page from the Link header, if any. A 404
// wraps ErrNotFound and a spent rate limit wraps ErrRateLimited.
func GetJSON(ctx context.Context, client *http.Client, url, token string, v any) (next string, err error) {
	return send(ctx, client, http.MethodGet, url, token, nil, v)
}

// request builds one GitHub request. It is the only place the headers are set, and so the
// only place the token touches one.
func request(ctx context.Context, method, url, token string, body []byte) (*http.Request, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "ahto")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return req, nil
}

// send makes one GitHub request: body (JSON, or nil) goes out and a 2xx answer is decoded
// into v when v is not nil. It returns the next page from the Link header, if any.
func send(ctx context.Context, client *http.Client, method, url, token string, body []byte, v any) (next string, err error) {
	if token == "" && method != http.MethodGet {
		return "", ErrNoToken
	}
	req, err := request(ctx, method, url, token, body)
	if err != nil {
		return "", err
	}
	resp, err := pinned(client).Do(req)
	if err != nil {
		return "", fmt.Errorf("asking GitHub: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if err := status(resp, "GitHub"); err != nil {
		return "", err
	}
	if v != nil {
		if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(v); err != nil {
			return "", fmt.Errorf("reading GitHub's answer: %w", err)
		}
	}
	return nextLink(resp.Header.Get("Link")), nil
}

func status(resp *http.Response, who string) error {
	switch {
	case resp.StatusCode/100 == 2:
		return nil
	case resp.StatusCode == http.StatusNotFound:
		return fmt.Errorf("%s answered 404 for %s: %w", who, resp.Request.URL.Path, ErrNotFound)
	case (resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests) &&
		(resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != ""):
		return &LimitError{Wait: limitWait(resp.Header), err: fmt.Errorf("%s: %w (set GH_TOKEN for a higher limit)", who, ErrRateLimited)}
	}
	return &StatusError{Who: who, Status: resp.Status, Code: resp.StatusCode, Path: resp.Request.URL.Path}
}

// LimitError is a spent rate limit (errors.Is ErrRateLimited) with how long the forge says to
// wait before the next request; 0 when it does not say.
type LimitError struct {
	Wait time.Duration
	err  error
}

func (e *LimitError) Error() string { return e.Unwrap().Error() }
func (e *LimitError) Unwrap() error { return cmp.Or(e.err, ErrRateLimited) }

// limitWait reads Retry-After (seconds), else X-RateLimit-Reset (Unix time).
func limitWait(h http.Header) time.Duration {
	if n, err := strconv.ParseInt(h.Get("Retry-After"), 10, 32); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	if n, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil && h.Get("X-RateLimit-Remaining") == "0" {
		return max(time.Until(time.Unix(n, 0)), 0)
	}
	return 0
}

// StatusError is any other non-2xx answer; a caller that must tell a 401 from a 5xx (the
// sign-in providers' checks) reads Code. It never holds the request's headers or body.
type StatusError struct {
	Who, Status, Path string
	Code              int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s answered %s for %s", e.Who, e.Status, e.Path)
}

// nextLink is the rel="next" URL of a Link header.
func nextLink(h string) string {
	for part := range strings.SplitSeq(h, ",") {
		url, params, ok := strings.Cut(part, ";")
		if !ok || !strings.Contains(params, `rel="next"`) {
			continue
		}
		return strings.Trim(strings.TrimSpace(url), "<>")
	}
	return ""
}

// clip keeps a body to 64 KiB, cut at a rune boundary.
func clip(s string) string { return words.Clip(s, 64<<10) }

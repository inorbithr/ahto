// Package forge reads the review that landed a commit from the forge that hosts it: the
// GitHub pull request, or the Gerrit change named by the commit's Reviewed-on trailer.
// It reads public answers only, decodes no email field, and is the one place ahto asks
// GitHub's REST API for JSON (the update check in src/base uses GetJSON too).
package forge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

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
	// GitHubToken is sent to GitHub only; empty reads GH_TOKEN, then GITHUB_TOKEN.
	GitHubToken string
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

func (c *Client) token() string {
	if c.GitHubToken != "" {
		return c.GitHubToken
	}
	if t := os.Getenv("GH_TOKEN"); t != "" {
		return t
	}
	return os.Getenv("GITHUB_TOKEN")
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
	req, err := request(ctx, method, url, token, body)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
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
		return fmt.Errorf("%s: %w (set GH_TOKEN for a higher limit)", who, ErrRateLimited)
	}
	return fmt.Errorf("%s answered %s for %s", who, resp.Status, resp.Request.URL.Path)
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

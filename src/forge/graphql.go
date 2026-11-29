package forge

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// loginBatch is the most commits asked in one GraphQL query, one alias each.
const loginBatch = 100

// ErrNoToken is CommitLogins without a GitHub token: GitHub's GraphQL API answers no
// anonymous call.
var ErrNoToken = errors.New("no GitHub token (set GH_TOKEN or GITHUB_TOKEN)")

// HasToken is whether the Client has a GitHub token to send.
func (c *Client) HasToken() bool { return c.token() != "" }

// CommitLogins asks GitHub which account authored each commit of oids in the repository
// named name (github.com/<owner>/<repo>): the login of the account GitHub links the
// commit's author email to, or "" when it links none. A commit GitHub does not know is
// left out. It sends loginBatch commits per query and needs a token (ErrNoToken); a name
// that is not a GitHub repository answers nothing. It reads the login only, never an email.
func (c *Client) CommitLogins(ctx context.Context, name string, oids []string) (map[string]string, error) {
	owner, repo, ok := githubRepo(name)
	if !ok {
		return nil, nil
	}
	token := c.token()
	if token == "" {
		return nil, ErrNoToken
	}
	out := map[string]string{}
	for chunk := range slices.Chunk(oids, loginBatch) {
		if err := c.commitLogins(ctx, token, owner, repo, chunk, out); err != nil {
			return out, err
		}
	}
	return out, nil
}

func (c *Client) commitLogins(ctx context.Context, token, owner, repo string, oids []string, out map[string]string) error {
	var q strings.Builder
	q.WriteString("query($owner: String!, $name: String!) { repository(owner: $owner, name: $name) {")
	for i, oid := range oids {
		if _, err := hex.DecodeString(oid); err != nil || (len(oid) != 40 && len(oid) != 64) {
			return fmt.Errorf("asking GitHub for the author of %q: not a commit id", oid)
		}
		fmt.Fprintf(&q, " c%d: object(oid: %q) { ... on Commit { author { user { login } } } }", i, oid)
	}
	q.WriteString(" } }")
	body, err := json.Marshal(map[string]any{"query": q.String(), "variables": map[string]string{"owner": owner, "name": repo}})
	if err != nil {
		return err
	}
	api := c.GitHubAPI
	if api == "" {
		api = GitHubAPI
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, api+"/graphql", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "ahto")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.client().Do(req)
	if err != nil {
		return fmt.Errorf("asking GitHub: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if err := status(resp, "GitHub"); err != nil {
		return err
	}
	var a struct {
		Data struct {
			Repository map[string]*struct {
				Author *struct {
					User *struct{ Login string } `json:"user"`
				} `json:"author"`
			} `json:"repository"`
		} `json:"data"`
		Errors []struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&a); err != nil {
		return fmt.Errorf("reading GitHub's answer: %w", err)
	}
	for _, e := range a.Errors {
		switch e.Type {
		case "RATE_LIMITED":
			return fmt.Errorf("GitHub: %w", ErrRateLimited)
		case "NOT_FOUND":
			if a.Data.Repository == nil {
				return fmt.Errorf("GitHub has no repository %s/%s: %w", owner, repo, ErrNotFound)
			}
		}
	}
	if a.Data.Repository == nil && len(a.Errors) > 0 {
		return fmt.Errorf("GitHub: %s", a.Errors[0].Message)
	}
	for i, oid := range oids {
		o := a.Data.Repository["c"+strconv.Itoa(i)]
		if o == nil {
			continue // GitHub does not know the commit
		}
		login := ""
		if o.Author != nil && o.Author.User != nil {
			login = o.Author.User.Login
		}
		out[oid] = login
	}
	return nil
}

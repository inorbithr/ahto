package forge

import (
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

// ErrNoToken is a call that needs a GitHub token (CommitLogins: GitHub's GraphQL API answers
// no anonymous call; every write) made without one.
var ErrNoToken = errors.New("no GitHub token (set tasks.issues.token, GH_TOKEN or GITHUB_TOKEN, or sign in with gh)")

// HasToken is whether the Client has a GitHub token to send.
func (c *Client) HasToken() bool { return c.token(context.Background()) != "" }

// CommitLogins asks GitHub which account authored each commit of oids in the repository
// named name (github.com/<owner>/<repo>): the login of the account GitHub links the
// commit's author email to, or "" when it links none. A commit GitHub does not know is
// left out. It sends loginBatch commits per query and needs a token (ErrNoToken); a name
// that is not a GitHub repository answers nothing. It reads the login only, never an email.
func (c *Client) CommitLogins(ctx context.Context, name string, oids []string) (map[string]string, error) {
	owner, repo, ok := GitHubRepo(name)
	if !ok {
		return nil, nil
	}
	token := c.token(ctx).Reveal()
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
	var data struct {
		Repository map[string]*struct {
			Author *struct {
				User *struct{ Login string } `json:"user"`
			} `json:"author"`
		} `json:"repository"`
	}
	errs, err := c.graphql(ctx, token, q.String(), map[string]string{"owner": owner, "name": repo}, &data)
	if err != nil {
		return err
	}
	for _, e := range errs {
		if e.Type == "NOT_FOUND" && data.Repository == nil {
			return fmt.Errorf("GitHub has no repository %s/%s: %w", owner, repo, ErrNotFound)
		}
	}
	if data.Repository == nil && len(errs) > 0 {
		return fmt.Errorf("GitHub: %s", errs[0].Message)
	}
	for i, oid := range oids {
		o := data.Repository["c"+strconv.Itoa(i)]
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

// graphQLError is one entry of the errors of a GraphQL answer; Path is the field it is about.
type graphQLError struct {
	Type    string `json:"type"`
	Message string `json:"message"`
	Path    []any  `json:"path"`
}

// graphql asks GitHub's GraphQL API query with vars and decodes the data of the answer into
// data. GitHub answers a query it could only partly run with both, so the errors are returned
// for the caller to judge; a spent rate limit is a LimitError.
func (c *Client) graphql(ctx context.Context, token, query string, vars, data any) ([]graphQLError, error) {
	body, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return nil, err
	}
	api := c.GitHubAPI
	if api == "" {
		api = GitHubAPI
	}
	req, err := request(ctx, http.MethodPost, api+"/graphql", token, body)
	if err != nil {
		return nil, err
	}
	resp, err := pinned(c.client()).Do(req)
	if err != nil {
		return nil, fmt.Errorf("asking GitHub: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if err := status(resp, "GitHub"); err != nil {
		return nil, err
	}
	a := struct {
		Data   any            `json:"data"`
		Errors []graphQLError `json:"errors"`
	}{Data: data}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&a); err != nil {
		return nil, fmt.Errorf("reading GitHub's answer: %w", err)
	}
	for _, e := range a.Errors {
		if e.Type == "RATE_LIMITED" {
			return nil, &LimitError{Wait: limitWait(resp.Header), err: fmt.Errorf("GitHub: %w", ErrRateLimited)}
		}
	}
	return a.Errors, nil
}

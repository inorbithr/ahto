package forge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Issue is a GitHub issue as the task sync reads it.
type Issue struct {
	Number int64
	URL    string
	Title  string
	// State is "open", "closed_completed" or "closed_not_planned".
	State string
	// Pulls are the pull requests that mention the issue, from its timeline.
	Pulls []Pull
}

// Pull is a pull request linked to an issue.
type Pull struct {
	Number int64
	URL    string
	// State is "open", "merged" or "closed".
	State string
}

type ghIssue struct {
	Number      int64  `json:"number"`
	HTMLURL     string `json:"html_url"`
	Title       string `json:"title"`
	Body        string `json:"body"`
	State       string `json:"state"`
	StateReason string `json:"state_reason"`
	PullRequest *struct {
		URL string `json:"url"`
	} `json:"pull_request"`
}

type ghEvent struct {
	Event  string `json:"event"`
	Source struct {
		Issue *struct {
			Number      int64  `json:"number"`
			HTMLURL     string `json:"html_url"`
			State       string `json:"state"`
			PullRequest *struct {
				MergedAt *string `json:"merged_at"`
			} `json:"pull_request"`
			Repository struct {
				FullName string `json:"full_name"`
			} `json:"repository"`
		} `json:"issue"`
	} `json:"source"`
}

func (c *Client) api() string {
	if c.GitHubAPI != "" {
		return c.GitHubAPI
	}
	return GitHubAPI
}

// issuePath is /repos/owner/repo/issues/n for the repository key host/owner/repo.
func issuePath(repo string, n int64, more string) (string, error) {
	owner, name, ok := GitHubRepo(repo)
	if !ok {
		return "", fmt.Errorf("%q is not a GitHub repository", repo)
	}
	return "/repos/" + owner + "/" + name + "/issues/" + strconv.FormatInt(n, 10) + more, nil
}

// GetIssue reads issue n of the repository key (github.com/owner/repo) and the pull
// requests its timeline shows as referencing it. A pull request is never an issue: a
// number that names one answers ErrNotFound.
func (c *Client) GetIssue(ctx context.Context, repo string, n int64) (*Issue, error) {
	path, err := issuePath(repo, n, "")
	if err != nil {
		return nil, err
	}
	var gi ghIssue
	if _, err := c.get(ctx, c.api()+path, &gi); err != nil {
		return nil, err
	}
	if gi.PullRequest != nil {
		return nil, fmt.Errorf("%s#%d is a pull request, not an issue: %w", repo, n, ErrNotFound)
	}
	out := &Issue{Number: gi.Number, URL: gi.HTMLURL, Title: gi.Title, State: "open"}
	if gi.State == "closed" {
		out.State = "closed_completed"
		if gi.StateReason == "not_planned" {
			out.State = "closed_not_planned"
		}
	}
	var events []ghEvent
	if err := pagesOf(ctx, c, c.api()+path+"/timeline", &events); err != nil {
		return nil, err
	}
	seen := map[int64]bool{}
	for _, e := range events {
		i := e.Source.Issue
		if e.Event != "cross-referenced" || i == nil || i.PullRequest == nil || seen[i.Number] {
			continue
		}
		if r := i.Repository.FullName; r != "" && !strings.EqualFold("github.com/"+r, strings.TrimSuffix(repo, ".git")) {
			continue // a pull request of another repository
		}
		seen[i.Number] = true
		p := Pull{Number: i.Number, URL: i.HTMLURL, State: i.State}
		if i.PullRequest.MergedAt != nil {
			p.State = "merged"
		}
		out.Pulls = append(out.Pulls, p)
	}
	return out, nil
}

// CommentIssue adds a comment to issue n. It is the only comment call ahto makes.
func (c *Client) CommentIssue(ctx context.Context, repo string, n int64, text string) error {
	path, err := issuePath(repo, n, "/comments")
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]string{"body": text})
	_, err = send(ctx, c.client(), http.MethodPost, c.api()+path, c.token(ctx).Reveal(), body, nil)
	return err
}

// Commented is whether a comment on issue n of the repository key contains text.
func (c *Client) Commented(ctx context.Context, repo string, n int64, text string) (bool, error) {
	path, err := issuePath(repo, n, "/comments")
	if err != nil {
		return false, err
	}
	var talk []ghComment
	if err := pagesOf(ctx, c, c.api()+path, &talk); err != nil {
		return false, err
	}
	return slices.ContainsFunc(talk, func(m ghComment) bool { return strings.Contains(m.Body, text) }), nil
}

// CloseIssue closes issue n, as completed or as not planned. It is the only close call ahto makes.
func (c *Client) CloseIssue(ctx context.Context, repo string, n int64, completed bool) error {
	path, err := issuePath(repo, n, "")
	if err != nil {
		return err
	}
	reason := "not_planned"
	if completed {
		reason = "completed"
	}
	body, _ := json.Marshal(map[string]string{"state": "closed", "state_reason": reason})
	_, err = send(ctx, c.client(), http.MethodPatch, c.api()+path, c.token(ctx).Reveal(), body, nil)
	return err
}

// PullNumber is the number of the pull request that url names, when it is one of the
// repository key (github.com/owner/repo).
func PullNumber(repo, url string) (int, bool) {
	owner, name, ok := GitHubRepo(repo)
	want := "https://github.com/" + owner + "/" + name + "/pull/"
	if !ok || len(url) <= len(want) || !strings.EqualFold(url[:len(want)], want) {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSuffix(url[len(want):], "/"))
	return n, err == nil && n > 0
}

// ParseIssueRef reads an issue named as owner/repo#123, github.com/owner/repo#123 or the
// issue's web address (https://github.com/owner/repo/issues/123) into the repository key
// (github.com/owner/repo) and the number.
func ParseIssueRef(s string) (repo string, n int64, err error) {
	s = strings.TrimSpace(s)
	bad := fmt.Errorf("%q is not a GitHub issue: write owner/repo#123 or the issue's address", s)
	var rest, num string
	switch {
	case strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://"):
		_, after, _ := strings.Cut(s, "://")
		after, _, _ = strings.Cut(after, "?")
		after, _, _ = strings.Cut(after, "#")
		parts := strings.Split(strings.TrimSuffix(after, "/"), "/")
		if len(parts) != 5 || parts[0] != "github.com" || parts[3] != "issues" {
			return "", 0, bad
		}
		rest, num = parts[0]+"/"+parts[1]+"/"+parts[2], parts[4]
	default:
		var ok bool
		if rest, num, ok = strings.Cut(s, "#"); !ok {
			return "", 0, bad
		}
		if !strings.HasPrefix(rest, "github.com/") {
			rest = "github.com/" + rest
		}
	}
	if _, _, ok := GitHubRepo(rest); !ok {
		return "", 0, bad
	}
	n, perr := strconv.ParseInt(num, 10, 64)
	if perr != nil || n <= 0 {
		return "", 0, bad
	}
	return rest, n, nil
}

// IssueURL is the web address of issue n of the repository key.
func IssueURL(repo string, n int64) string {
	return "https://" + repo + "/issues/" + strconv.FormatInt(n, 10)
}

// NewIssue is an issue to file.
type NewIssue struct {
	Title  string
	Body   string
	Labels []string
}

// CreateIssue files an issue in the repository key and returns its number and web address.
// It is the one create call ahto makes; the caller looks for an earlier try first
// (FindIssue).
func (c *Client) CreateIssue(ctx context.Context, repo string, in NewIssue) (int64, string, error) {
	owner, name, ok := GitHubRepo(repo)
	if !ok {
		return 0, "", fmt.Errorf("%q is not a GitHub repository", repo)
	}
	req := map[string]any{"title": in.Title, "body": in.Body}
	if len(in.Labels) > 0 {
		req["labels"] = in.Labels
	}
	body, _ := json.Marshal(req)
	var out ghIssue
	if _, err := send(ctx, c.client(), http.MethodPost, c.api()+"/repos/"+owner+"/"+name+"/issues", c.token(ctx).Reveal(), body, &out); err != nil {
		return 0, "", err
	}
	return out.Number, out.HTMLURL, nil
}

// FindIssue is the issue of the repository key whose body holds marker, or 0. It asks the
// search index first, and, because the index lags a new issue by seconds, scans the
// issues changed since since as well. A pull request is never the answer.
func (c *Client) FindIssue(ctx context.Context, repo, marker, term string, since time.Time) (int64, string, error) {
	owner, name, ok := GitHubRepo(repo)
	if !ok {
		return 0, "", fmt.Errorf("%q is not a GitHub repository", repo)
	}
	match := func(items []ghIssue) (int64, string) {
		for _, it := range items {
			if it.PullRequest == nil && strings.Contains(it.Body, marker) {
				return it.Number, it.HTMLURL
			}
		}
		return 0, ""
	}
	var found struct {
		Items []ghIssue `json:"items"`
	}
	q := url.QueryEscape(term + " repo:" + owner + "/" + name + " in:body is:issue")
	if _, err := c.get(ctx, c.api()+"/search/issues?per_page=10&q="+q, &found); err != nil {
		return 0, "", err
	}
	if n, u := match(found.Items); n != 0 {
		return n, u, nil
	}
	var recent []ghIssue
	list := c.api() + "/repos/" + owner + "/" + name + "/issues?state=all&since=" + url.QueryEscape(since.UTC().Format(time.RFC3339))
	if err := pagesOf(ctx, c, list, &recent); err != nil {
		return 0, "", err
	}
	n, u := match(recent)
	return n, u, nil
}

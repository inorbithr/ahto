package forge

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// pages caps the pages read of one list (100 entries each).
const pages = 10

// prRef is the "(#123)" GitHub adds to a squash-merged subject.
var prRef = regexp.MustCompile(`\(#(\d+)\)\s*$`)

// GitHubRepo splits github.com/<owner>/<repo>.
func GitHubRepo(name string) (owner, repo string, ok bool) {
	rest, ok := strings.CutPrefix(strings.TrimSuffix(name, ".git"), "github.com/")
	if !ok {
		return "", "", false
	}
	owner, repo, ok = strings.Cut(rest, "/")
	return owner, repo, ok && owner != "" && repo != "" && !strings.Contains(repo, "/")
}

type ghUser struct {
	Login string `json:"login"`
}

type ghPull struct {
	Number         int64      `json:"number"`
	HTMLURL        string     `json:"html_url"`
	Title          string     `json:"title"`
	State          string     `json:"state"`
	MergedAt       *time.Time `json:"merged_at"`
	MergeCommitSHA string     `json:"merge_commit_sha"`
	User           *ghUser    `json:"user"`
	Body           string     `json:"body"`
	CreatedAt      time.Time  `json:"created_at"`
	Base           struct {
		Repo struct {
			Private bool `json:"private"`
		} `json:"repo"`
	} `json:"base"`
}

type ghReview struct {
	User        *ghUser   `json:"user"`
	State       string    `json:"state"`
	Body        string    `json:"body"`
	SubmittedAt time.Time `json:"submitted_at"`
}

type ghComment struct {
	User         *ghUser   `json:"user"`
	Body         string    `json:"body"`
	CreatedAt    time.Time `json:"created_at"`
	Path         string    `json:"path"`
	Line         *int      `json:"line"`
	OriginalLine *int      `json:"original_line"`
	Side         string    `json:"side"`
}

func login(u *ghUser) string {
	if u == nil {
		return ""
	}
	return u.Login
}

func (c *Client) github(ctx context.Context, owner, repo, sha, message string) (*Review, error) {
	api := c.GitHubAPI
	if api == "" {
		api = GitHubAPI
	}
	base := api + "/repos/" + owner + "/" + repo
	pr, err := c.findPull(ctx, base, sha, message)
	if err != nil || pr == nil || pr.Base.Repo.Private {
		return nil, err
	}
	out := &Review{Kind: "github_pr", Number: pr.Number, URL: pr.HTMLURL, Title: pr.Title,
		State: pr.State, Author: login(pr.User)}
	if pr.MergedAt != nil {
		out.State = "merged"
	}
	if strings.TrimSpace(pr.Body) != "" {
		out.Messages = append(out.Messages, Message{Author: out.Author, Time: pr.CreatedAt, Body: clip(pr.Body)})
	}
	n := strconv.FormatInt(pr.Number, 10)

	var reviews []ghReview
	if err := pagesOf(ctx, c, base+"/pulls/"+n+"/reviews", &reviews); err != nil {
		return nil, err
	}
	verdict := map[string]string{}
	var order []string
	for _, r := range reviews {
		who := login(r.User)
		v := strings.ToLower(r.State)
		switch v {
		case "approved", "changes_requested":
			if _, seen := verdict[who]; !seen {
				order = append(order, who)
			}
			verdict[who] = v
		case "commented":
			if _, seen := verdict[who]; !seen {
				order = append(order, who)
				verdict[who] = v
			}
		}
		if strings.TrimSpace(r.Body) != "" {
			out.Messages = append(out.Messages, Message{Author: who, Time: r.SubmittedAt, Body: clip(r.Body)})
		}
	}
	for _, who := range order {
		if who != out.Author {
			out.Reviewers = append(out.Reviewers, Reviewer{Name: who, Verdict: verdict[who]})
		}
	}

	var talk []ghComment
	if err := pagesOf(ctx, c, base+"/issues/"+n+"/comments", &talk); err != nil {
		return nil, err
	}
	for _, m := range talk {
		out.Messages = append(out.Messages, Message{Author: login(m.User), Time: m.CreatedAt, Body: clip(m.Body)})
	}
	sort.SliceStable(out.Messages, func(i, j int) bool { return out.Messages[i].Time.Before(out.Messages[j].Time) })

	var inline []ghComment
	if err := pagesOf(ctx, c, base+"/pulls/"+n+"/comments", &inline); err != nil {
		return nil, err
	}
	for _, m := range inline {
		line := m.Line
		if line == nil {
			line = m.OriginalLine
		}
		cm := Comment{Author: login(m.User), Time: m.CreatedAt, Path: m.Path, Side: "new", Body: clip(m.Body)}
		if line != nil {
			cm.Line = *line
		}
		if m.Side == "LEFT" {
			cm.Side = "old"
		}
		out.Comments = append(out.Comments, cm)
	}
	return out, nil
}

// findPull is the merged pull request whose merge commit is sha, else the one the
// subject names with "(#N)" when it is merged.
func (c *Client) findPull(ctx context.Context, base, sha, message string) (*ghPull, error) {
	var pulls []ghPull
	_, err := GetJSON(ctx, c.client(), base+"/commits/"+sha+"/pulls", c.token(), &pulls)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	for i := range pulls {
		if pulls[i].MergeCommitSHA == sha {
			return &pulls[i], nil
		}
	}
	for i := range pulls {
		if pulls[i].MergedAt != nil {
			return &pulls[i], nil
		}
	}
	subject, _, _ := strings.Cut(message, "\n")
	m := prRef.FindStringSubmatch(subject)
	if m == nil {
		return nil, nil
	}
	var pr ghPull
	if _, err := GetJSON(ctx, c.client(), base+"/pulls/"+m[1], c.token(), &pr); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if pr.MergedAt == nil {
		return nil, nil
	}
	return &pr, nil
}

// pagesOf reads every page of a GitHub list into out, up to pages pages.
func pagesOf[T any](ctx context.Context, c *Client, url string, out *[]T) error {
	sep := "?"
	if strings.Contains(url, "?") {
		sep = "&"
	}
	url += sep + "per_page=100"
	for i := 0; url != "" && i < pages; i++ {
		var page []T
		next, err := GetJSON(ctx, c.client(), url, c.token(), &page)
		if err != nil {
			return err
		}
		*out = append(*out, page...)
		url = next
	}
	return nil
}

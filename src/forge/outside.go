package forge

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"
)

// The reads of `ahto check outside` (atlas/rfc/0075): a pull request as data. All are GETs;
// repo is "owner/name". What comes back that a stranger wrote is for judging, never for
// printing.

// OutsidePull is what GitHub says of one pull request.
type OutsidePull struct {
	ChangedFiles int    `json:"changed_files"`
	Title        string `json:"title"`
	User         struct {
		Login string `json:"login"`
	} `json:"user"`
	Created time.Time `json:"created_at"`
	Head    PullRef   `json:"head"`
	Base    PullRef   `json:"base"`
}

// PullRef is one end of a pull request. Repo is nil when the repository is gone.
type PullRef struct {
	SHA  string `json:"sha"`
	Ref  string `json:"ref"`
	Repo *struct {
		ID            int64  `json:"id"`
		DefaultBranch string `json:"default_branch"`
	} `json:"repo"`
}

// PullFile is one file of a pull request: SHA is the blob of the new text.
type PullFile struct {
	Path     string `json:"filename"`
	Previous string `json:"previous_filename"`
	Status   string `json:"status"`
	SHA      string `json:"sha"`
}

// TreeEntry is one entry of a tree, as git has it.
type TreeEntry struct {
	Mode, Type, SHA string
	Size            int64
}

func (c *Client) repoURL(repo, rest string) string { return c.api() + "/repos/" + repo + rest }

// GetPull reads one pull request.
func (c *Client) GetPull(ctx context.Context, repo string, n int) (OutsidePull, error) {
	var p OutsidePull
	_, err := c.get(ctx, c.repoURL(repo, "/pulls/"+strconv.Itoa(n)), &p)
	return p, err
}

// PullFiles lists a pull request's files, at most limit: a longer list is cut there.
func (c *Client) PullFiles(ctx context.Context, repo string, n, limit int) ([]PullFile, error) {
	var out []PullFile
	for u := c.repoURL(repo, "/pulls/"+strconv.Itoa(n)+"/files?per_page=100"); u != "" && len(out) < limit; {
		var page []PullFile
		next, err := c.get(ctx, u, &page)
		if err != nil {
			return nil, err
		}
		out, u = append(out, page...), next
	}
	return out[:min(len(out), limit)], nil
}

// BranchHead is the commit a branch points at.
func (c *Client) BranchHead(ctx context.Context, repo, branch string) (string, error) {
	var r struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	_, err := c.get(ctx, c.repoURL(repo, "/git/ref/heads/"+url.PathEscape(branch)), &r)
	return r.Object.SHA, err
}

// MergeBase is the commit where head left base.
func (c *Client) MergeBase(ctx context.Context, repo, base, head string) (string, error) {
	var r struct {
		MergeBase struct {
			SHA string `json:"sha"`
		} `json:"merge_base_commit"`
	}
	_, err := c.get(ctx, c.repoURL(repo, "/compare/"+url.PathEscape(base)+"..."+url.PathEscape(head)+"?per_page=1"), &r)
	return r.MergeBase.SHA, err
}

// Tree is every entry of a commit's tree by path. A tree GitHub cuts is an error.
func (c *Client) Tree(ctx context.Context, repo, commit string) (map[string]TreeEntry, error) {
	var r struct {
		Truncated bool `json:"truncated"`
		Tree      []struct {
			Path string `json:"path"`
			Mode string `json:"mode"`
			Type string `json:"type"`
			SHA  string `json:"sha"`
			Size int64  `json:"size"`
		} `json:"tree"`
	}
	if _, err := c.get(ctx, c.repoURL(repo, "/git/trees/"+url.PathEscape(commit)+"?recursive=1"), &r); err != nil {
		return nil, err
	}
	if r.Truncated {
		return nil, errors.New("GitHub cut the tree")
	}
	out := make(map[string]TreeEntry, len(r.Tree))
	for _, e := range r.Tree {
		out[e.Path] = TreeEntry{Mode: e.Mode, Type: e.Type, SHA: e.SHA, Size: e.Size}
	}
	return out, nil
}

// Blob is the bytes of one blob.
func (c *Client) Blob(ctx context.Context, repo, sha string) ([]byte, error) {
	var r struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}
	if _, err := c.get(ctx, c.repoURL(repo, "/git/blobs/"+url.PathEscape(sha)), &r); err != nil {
		return nil, err
	}
	if r.Encoding != "base64" {
		return nil, fmt.Errorf("a blob encoded as %q", r.Encoding)
	}
	return base64.StdEncoding.DecodeString(r.Content) // it skips the line breaks
}

// OutsideApproval is the repository's setting for runs of outside authors' workflows. It
// takes a login that may read the repository's settings.
func (c *Client) OutsideApproval(ctx context.Context, repo string) (string, error) {
	var r struct {
		Policy string `json:"approval_policy"`
	}
	_, err := c.get(ctx, c.repoURL(repo, "/actions/permissions/fork-pr-contributor-approval"), &r)
	return r.Policy, err
}

// UserSince is when an account was made.
func (c *Client) UserSince(ctx context.Context, login string) (time.Time, error) {
	var r struct {
		Created time.Time `json:"created_at"`
	}
	_, err := c.get(ctx, c.api()+"/users/"+url.PathEscape(login), &r)
	return r.Created, err
}

// SearchPulls counts the pull requests a search query finds, and in how many repositories
// the first hundred of them are.
func (c *Client) SearchPulls(ctx context.Context, query string) (total, repos int, err error) {
	var r struct {
		Total int `json:"total_count"`
		Items []struct {
			Repo string `json:"repository_url"`
		} `json:"items"`
	}
	if _, err := c.get(ctx, c.api()+"/search/issues?per_page=100&q="+url.QueryEscape(query), &r); err != nil {
		return 0, 0, err
	}
	in := map[string]bool{}
	for _, i := range r.Items {
		in[i.Repo] = true
	}
	return r.Total, len(in), nil
}

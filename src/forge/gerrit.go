package forge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"time"
)

// trailer is the Reviewed-on line Gerrit's submit writes, limited to the public
// *-review.googlesource.com hosts.
var trailer = regexp.MustCompile(`(?m)^Reviewed-on:\s*https://([a-z0-9-]+-review\.googlesource\.com)/c/([A-Za-z0-9._/-]+)/\+/(\d+)\s*$`)

// gerritTime is how Gerrit writes a time, always UTC.
const gerritTime = "2006-01-02 15:04:05.000000000"

type gerritRef struct {
	host, project string
	number        int64
}

func reviewedOn(message string) (gerritRef, bool) {
	all := trailer.FindAllStringSubmatch(message, -1)
	if len(all) == 0 {
		return gerritRef{}, false
	}
	m := all[len(all)-1]
	n, err := strconv.ParseInt(m[3], 10, 64)
	if err != nil {
		return gerritRef{}, false
	}
	return gerritRef{host: m[1], project: m[2], number: n}, true
}

type gerritAccount struct {
	Name string `json:"name"`
}

func name(a *gerritAccount) string {
	if a == nil {
		return ""
	}
	return a.Name
}

type gerritChange struct {
	Subject string         `json:"subject"`
	Status  string         `json:"status"`
	Owner   *gerritAccount `json:"owner"`
	Labels  map[string]struct {
		All []struct {
			Name  string `json:"name"`
			Value int    `json:"value"`
		} `json:"all"`
	} `json:"labels"`
	Messages []struct {
		Author  *gerritAccount `json:"author"`
		Date    string         `json:"date"`
		Message string         `json:"message"`
	} `json:"messages"`
}

type gerritComment struct {
	Author  *gerritAccount `json:"author"`
	Line    int            `json:"line"`
	Side    string         `json:"side"`
	Message string         `json:"message"`
	Updated string         `json:"updated"`
}

func (c *Client) gerrit(ctx context.Context, ref gerritRef) (*Review, error) {
	base := "https://" + ref.host
	if c.GerritBase != nil {
		base = c.GerritBase(ref.host)
	}
	n := strconv.FormatInt(ref.number, 10)
	id := url.PathEscape(ref.project) + "~" + n
	var ch gerritChange
	if err := c.gerritJSON(ctx, base+"/changes/"+id+"/detail", &ch); err != nil {
		return nil, err
	}
	out := &Review{Kind: "gerrit_change", Number: ref.number,
		URL:   "https://" + ref.host + "/c/" + ref.project + "/+/" + n,
		Title: ch.Subject, State: gerritState(ch.Status), Author: name(ch.Owner)}

	labels := make([]string, 0, len(ch.Labels))
	for l := range ch.Labels {
		labels = append(labels, l)
	}
	sort.Strings(labels)
	for _, l := range labels {
		for _, v := range ch.Labels[l].All {
			if v.Value == 0 || v.Name == "" {
				continue
			}
			out.Reviewers = append(out.Reviewers, Reviewer{Name: v.Name, Verdict: fmt.Sprintf("%s%+d", l, v.Value)})
		}
	}
	for _, m := range ch.Messages {
		out.Messages = append(out.Messages, Message{Author: name(m.Author), Time: parseGerritTime(m.Date), Body: clip(m.Message)})
	}

	var comments map[string][]gerritComment
	if err := c.gerritJSON(ctx, base+"/changes/"+id+"/comments", &comments); err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(comments))
	for p := range comments {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		for _, m := range comments[p] {
			if p == "/PATCHSET_LEVEL" {
				out.Messages = append(out.Messages, Message{Author: name(m.Author), Time: parseGerritTime(m.Updated), Body: clip(m.Message)})
				continue
			}
			side := "new"
			if m.Side == "PARENT" {
				side = "old"
			}
			out.Comments = append(out.Comments, Comment{Author: name(m.Author), Time: parseGerritTime(m.Updated),
				Path: p, Line: m.Line, Side: side, Body: clip(m.Message)})
		}
	}
	sort.SliceStable(out.Messages, func(i, j int) bool { return out.Messages[i].Time.Before(out.Messages[j].Time) })
	sort.SliceStable(out.Comments, func(i, j int) bool {
		a, b := out.Comments[i], out.Comments[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		return a.Time.Before(b.Time)
	})
	return out, nil
}

func gerritState(s string) string {
	switch s {
	case "MERGED":
		return "merged"
	case "ABANDONED":
		return "abandoned"
	}
	return "open"
}

func parseGerritTime(s string) time.Time {
	t, err := time.Parse(gerritTime, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// gerritJSON GETs a Gerrit REST answer into v, without the )]}' line Gerrit puts first.
func (c *Client) gerritJSON(ctx context.Context, u string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "ahto")
	resp, err := c.client().Do(req)
	if err != nil {
		return fmt.Errorf("asking Gerrit: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if err := status(resp, "Gerrit"); err != nil {
		return err
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return fmt.Errorf("reading Gerrit's answer: %w", err)
	}
	body = bytes.TrimPrefix(body, []byte(")]}'"))
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("reading Gerrit's answer: %w", err)
	}
	return nil
}

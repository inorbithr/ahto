package forge

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/internal/words"
)

const (
	// PullsListed is the most open, and the most closed, pull requests one read lists.
	PullsListed = 50
	// closedFor is how long a merged or closed pull request stays in the list.
	closedFor = 24 * time.Hour
	// failedChecks is the most names of failed checks kept for one pull request.
	failedChecks = 20
	// nameBytes caps the name of a branch, a person or a check.
	nameBytes = 200
)

// The states of a PullStatus, of its Checks and of a Verdict.
const (
	PullOpen, PullMerged, PullClosed = "open", "merged", "closed"

	ChecksNone, ChecksPending, ChecksPassed, ChecksFailed, ChecksUnknown = "none", "pending", "passed", "failed", "unknown"

	ReviewApproved, ReviewChanges, ReviewCommented, ReviewDismissed = "APPROVED", "CHANGES_REQUESTED", "COMMENTED", "DISMISSED"
)

// PullStatus is where a pull request stands. It holds no words of others: no title, no
// description, no review text and no commit message.
type PullStatus struct {
	Number      int
	URL         string
	State       string
	MergeCommit string
	EndedAt     time.Time // when it was merged or closed
	Branch      string
	Base        string
	Head        string
	Draft       bool
	Conflict    *bool // nil while GitHub works it out
	Checks      Checks
	Reviews     []Verdict
}

// Checks sums the check runs and commit statuses of a pull request's head.
type Checks struct {
	State   string
	Total   int
	Running int      // not completed yet; State can be ChecksFailed while some still run
	Failed  []string // names
}

// Verdict is the last review of one person.
type Verdict struct {
	ID, Person, Verdict, Commit string
	At                          time.Time
}

// PullList is the answer of PullStates.
type PullList struct {
	// Repo is owner/repo as GitHub names it now; a renamed one answers to its old name too.
	Repo string
	// Listed are the numbers of the open pull requests, last changed first, then of those
	// closed in the last day; empty when the list was not asked.
	Listed []int
	// Pulls holds every pull request of Listed and every named one that GitHub answered.
	Pulls map[int]PullStatus
}

type gqlPull struct {
	Number      int
	URL         string
	State       string
	MergeCommit *struct{ Oid string }
	MergedAt    *time.Time
	ClosedAt    *time.Time
	HeadRefName string
	BaseRefName string
	HeadRefOid  string
	IsDraft     bool
	Mergeable   string
	Commits     *struct {
		Nodes []*struct {
			Commit struct {
				StatusCheckRollup *struct {
					State    string
					Contexts *struct {
						TotalCount                 int
						CheckRunCountsByState      []stateCount
						StatusContextCountsByState []stateCount
						Nodes                      []*struct {
							Name, Conclusion, Context, State string
						}
					}
				}
			}
		}
	}
	LatestReviews *struct {
		Nodes []*struct {
			ID          string
			Author      *struct{ Login string }
			State       string
			Commit      *struct{ Oid string }
			SubmittedAt *time.Time
		}
	}
}

// stateCount is how many check runs, or commit statuses, are in one state: GitHub counts all
// of them, not only the first hundred.
type stateCount struct {
	State string
	Count int
}

const pullFields = `fragment p on PullRequest { number url state mergeCommit { oid } mergedAt closedAt headRefName baseRefName headRefOid isDraft mergeable
 commits(last: 1) { nodes { commit { statusCheckRollup { state contexts(first: 100) { totalCount checkRunCountsByState { state count } statusContextCountsByState { state count } nodes { ... on CheckRun { name conclusion } ... on StatusContext { context state } } } } } } }
 latestReviews(first: 20) { nodes { id author { login } state commit { oid } submittedAt } } }`

// PullStates asks GitHub, in one GraphQL query, where pull requests of owner/repo stand: with
// list the open ones and those closed in the day before now, and always the named numbers,
// however old. A number GitHub has no pull request for is left out. Checks the token may not
// read are ChecksUnknown. It needs a token (ErrNoToken) and writes nothing.
func (c *Client) PullStates(ctx context.Context, owner, repo string, list bool, numbers []int, now time.Time) (PullList, error) {
	out := PullList{Pulls: map[int]PullStatus{}}
	token := c.token(ctx).Reveal()
	if token == "" {
		return out, ErrNoToken
	}
	var q strings.Builder
	q.WriteString("query($owner: String!, $name: String!) { repository(owner: $owner, name: $name) { nameWithOwner")
	if list {
		for _, l := range [...]struct{ alias, states string }{{"open", "OPEN"}, {"closed", "CLOSED, MERGED"}} {
			fmt.Fprintf(&q, " %s: pullRequests(states: [%s], first: %d, orderBy: {field: UPDATED_AT, direction: DESC}) { nodes { ...p } }", l.alias, l.states, PullsListed)
		}
	}
	for _, n := range numbers {
		fmt.Fprintf(&q, " n%d: pullRequest(number: %d) { ...p }", n, n)
	}
	q.WriteString(" } }\n" + pullFields)
	var data struct {
		Repository map[string]rawPulls `json:"repository"`
	}
	errs, err := c.graphql(ctx, token, q.String(), map[string]string{"owner": owner, "name": repo}, &data)
	if err != nil {
		return out, err
	}
	refused := false
	for _, e := range errs {
		switch {
		case slices.Contains(e.Path, any("statusCheckRollup")):
			refused = true
		case e.Type == "NOT_FOUND" && data.Repository == nil:
			return out, fmt.Errorf("GitHub has no repository %s/%s: %w", owner, repo, ErrNotFound)
		case e.Type == "NOT_FOUND" && len(e.Path) == 2: // a named number that is no pull request
		default:
			return out, fmt.Errorf("GitHub: %s", words.Clip(e.Message, nameBytes))
		}
	}
	if data.Repository == nil {
		return out, fmt.Errorf("reading GitHub's answer: no repository")
	}
	out.Repo = data.Repository["nameWithOwner"].text
	if list {
		for _, alias := range [...]string{"open", "closed"} {
			for _, p := range data.Repository[alias].nodes {
				if p == nil {
					continue
				}
				s := pullStatus(p, refused)
				if s.State != PullOpen && now.Sub(s.EndedAt) > closedFor {
					continue
				}
				out.Listed = append(out.Listed, s.Number)
				out.Pulls[s.Number] = s
			}
		}
	}
	for _, n := range numbers {
		if p := data.Repository["n"+strconv.Itoa(n)].one; p != nil {
			out.Pulls[n] = pullStatus(p, refused)
		}
	}
	return out, nil
}

// rawPulls is one field of the answer's repository: a list (nodes), one pull request, or the
// repository's own name.
type rawPulls struct {
	text  string
	nodes []*gqlPull
	one   *gqlPull
}

func (r *rawPulls) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		return json.Unmarshal(b, &r.text)
	}
	if len(b) == 0 || b[0] != '{' {
		return nil
	}
	var v struct {
		gqlPull
		Nodes []*gqlPull
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	if v.Nodes != nil {
		r.nodes = v.Nodes
	} else {
		r.one = &v.gqlPull
	}
	return nil
}

func pullStatus(p *gqlPull, refused bool) PullStatus {
	s := PullStatus{
		Number: p.Number, URL: p.URL, State: strings.ToLower(p.State), Draft: p.IsDraft,
		Branch: oneLine(p.HeadRefName), Base: oneLine(p.BaseRefName), Head: p.HeadRefOid,
		Checks: Checks{State: ChecksNone},
	}
	if s.State == PullMerged && p.MergeCommit != nil {
		s.MergeCommit = p.MergeCommit.Oid
	}
	if t := cmp.Or(p.MergedAt, p.ClosedAt); t != nil && s.State != PullOpen {
		s.EndedAt = *t
	}
	if p.Mergeable == "MERGEABLE" || p.Mergeable == "CONFLICTING" {
		conflict := p.Mergeable == "CONFLICTING"
		s.Conflict = &conflict
	}
	if p.Commits != nil && len(p.Commits.Nodes) > 0 && p.Commits.Nodes[0] != nil {
		if r := p.Commits.Nodes[0].Commit.StatusCheckRollup; r != nil {
			switch r.State {
			case "SUCCESS":
				s.Checks.State = ChecksPassed
			case "FAILURE", "ERROR":
				s.Checks.State = ChecksFailed
			default:
				s.Checks.State = ChecksPending
			}
			if r.Contexts != nil {
				s.Checks.Total = r.Contexts.TotalCount
				for _, c := range slices.Concat(r.Contexts.CheckRunCountsByState, r.Contexts.StatusContextCountsByState) {
					switch c.State { // GitHub's CheckRunState and StatusState that are no result yet
					case "QUEUED", "IN_PROGRESS", "PENDING", "WAITING", "REQUESTED", "EXPECTED":
						s.Checks.Running += c.Count
					}
				}
				for _, x := range r.Contexts.Nodes {
					if x == nil || len(s.Checks.Failed) == failedChecks {
						continue
					}
					switch cmp.Or(x.Conclusion, x.State) {
					case "FAILURE", "ERROR", "TIMED_OUT", "STARTUP_FAILURE", "ACTION_REQUIRED", "CANCELLED":
						s.Checks.Failed = append(s.Checks.Failed, oneLine(cmp.Or(x.Name, x.Context)))
					}
				}
			}
		}
	}
	if refused {
		s.Checks = Checks{State: ChecksUnknown}
	}
	if p.LatestReviews != nil {
		for _, r := range p.LatestReviews.Nodes {
			if r == nil || r.State == "PENDING" {
				continue
			}
			v := Verdict{ID: r.ID, Verdict: r.State}
			if r.Author != nil {
				v.Person = oneLine(r.Author.Login)
			}
			if r.Commit != nil {
				v.Commit = r.Commit.Oid
			}
			if r.SubmittedAt != nil {
				v.At = *r.SubmittedAt
			}
			s.Reviews = append(s.Reviews, v)
		}
	}
	return s
}

// oneLine is a name cut to one line of at most nameBytes.
func oneLine(s string) string { return words.Clip(strings.Join(strings.Fields(s), " "), nameBytes) }

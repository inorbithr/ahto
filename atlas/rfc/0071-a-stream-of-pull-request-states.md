---
kind: rfc
number: 71
title: A stream of pull request states
status: proposed
date: 2026-12-23
public: true
summary: "While somebody listens for a repository, ahto reads the state of its pull requests on GitHub once a minute and sends what differs, with the time of each read. It says merged with the merge commit, closed, checks and reviews. Off until the owner lists the repositories."
---

# A stream of pull request states

PRD 0002. Extends RFC 0046 (GitHub issues and their pull requests), whose client, token and glob setting it uses.
RFC 0029 (webhooks) stays as it is.

Diagram: art-52645a256af2fd9178b0 (artifacts/diagrams/pull-request-states.json)

## Asked

2026-12-23: a question to a person about a pull request should know by itself whether it was merged. A client that
shows such a question must not hold its own connection to GitHub. It needs: open, merged (with the merge commit) or
closed; the time ahto read it, and a message after each read also when nothing changed, so that "still open" and "not
read since" are not the same; pull requests named by number are answered however old they are; a read at once when asked.

## What exists (main at 2fe0fd35, read 2026-12-23)

- `src/forge` is the one GitHub client. `issue.go` reads issues with their pull requests, `github.go` the review that
  landed a commit, `graphql.go` account names. None reads checks, and none says merged for a pull request by its number.
- `task.TokenSource` finds the token: `tasks.issues.token`, then the logins of the machine.
- `WatchSnapshots` says that a crawl published. It says nothing of pull requests.
- No duplicate of this stream was found.

## Decided

**Two calls in the source service, one message.** `GetPulls` answers once, `WatchPulls` streams.

```proto
rpc GetPulls(GetPullsRequest) returns (GetPullsResponse);        // GET /v1/source/pulls
rpc WatchPulls(WatchPullsRequest) returns (stream WatchPullsResponse); // GET /v1/source/pulls/watch

message GetPullsRequest {             // WatchPullsRequest has the same fields
  string repo = 1;                    // github.com/<owner>/<repo>
  repeated int32 numbers = 2;         // these, however old; empty: the open ones and those closed in the last day
}
message GetPullsResponse {
  string repo = 1;
  google.protobuf.Timestamp read_at = 2; // the last read that succeeded
  repeated Pull pulls = 3;
  string problem = 4;                 // why the read after read_at failed; empty when it did not
  repeated int32 missing = 5;         // named numbers that GitHub does not answer
}
message WatchPullsResponse {
  string repo = 1;
  google.protobuf.Timestamp read_at = 2;
  repeated Pull pulls = 3;            // the first message: all; after it: those that differ, often none
  string problem = 4;
  bool all = 5;                       // pulls is all of them, not only those that differ
  repeated int32 missing = 6;         // named numbers that GitHub does not answer, in every message
}
message Pull {
  int32 number = 1;
  string url = 2;
  PullState state = 3;                // PULL_STATE_OPEN, PULL_STATE_MERGED, PULL_STATE_CLOSED
  string merge_commit = 4;            // the commit on the base branch, when merged
  google.protobuf.Timestamp ended_at = 5; // when it was merged or closed
  string branch = 6;
  string base = 7;
  string head = 8;                    // the full commit id
  bool draft = 9;
  optional bool conflict = 10;        // unset while GitHub works it out
  PullChecks checks = 11;
  repeated PullReview reviews = 12;   // the last verdict of each person
}
message PullChecks {
  ChecksState state = 1;              // CHECKS_STATE_NONE, _PENDING, _PASSED, _FAILED, _UNKNOWN
  int32 total = 2;
  repeated string failed = 3;         // names, at most 20
}
message PullReview {
  string id = 1;
  string person = 2;
  ReviewVerdict verdict = 3;          // REVIEW_VERDICT_APPROVED, _CHANGES_REQUESTED, _COMMENTED, _DISMISSED
  string commit = 4;                  // the commit that was reviewed
  google.protobuf.Timestamp at = 5;
}
```

- **A message after every read**, with the new `read_at`, also when `pulls` is empty. A failed read sends the old
  `read_at` and `problem`.
- **One reader for each repository**, started by the first listener and ended with the last. It reads every 60 seconds.
  All listeners share it; the numbers they name are read together. Nothing is read while nobody listens, and nothing is
  written to the lake.
- **A read at once.** A new stream and a `GetPulls` read at once, unless the last read is less than 5 seconds old and held
  the numbers asked for: then that one is the answer. So a client that wants to know now calls `GetPulls`.
- **State, not events.** What differs is found between two reads. After a break the first message has everything, so no
  step that matters is lost; the steps in between are.
- **Off until listed.** `source.pulls.repos` is a list of globs over `host/path`, as `tasks.issues.repos` is, empty by
  default. A repository that is not listed answers "not found", the same for one that does not exist. ahto's token may
  read more than a caller may see, so the caller never chooses freely what it reads.
- **Who may see it.** The same right as reading the repository. `never_share` is judged for each message, as on every
  stream (RFC 0062). A caller whose answers are filtered gets a repository only when the lake holds it under that name.
- **No words of others.** Titles, descriptions, review texts and commit messages are left out. Names of branches,
  people and checks are cut to one line.
- **Limits.** 50 open pull requests, the last changed first; 50 numbers in a request; 100 listeners.

**Rejected.** A `since` parameter (the state answers it). Webhooks as the source: a laptop has no public address; they
can later say "read now". Storing the states: nothing asks for their history, and the checks change after the fact.

## Cost

One GraphQL request for each read. By GitHub's rule, 50 pull requests with checks and reviews are 2 points, 120 an hour of
5,000. This is computed, not measured. A refusal for the limit is a `problem`, and the next read waits as long as GitHub says.

## To prove when it is built

- Merged, closed and reopened between two reads; a merge while nobody listened; a pull request from years ago by number.
- A message after a read without a change; a failed read; two listeners and one request; no request after the last left.
- A repository that is not listed, on `never_share`, or added to it while the stream is open.
- Whether a fine-grained token reads the checks. If it does not, `checks.state` is unknown and the rest is answered.

## Later

- A webhook that makes the reader read now.
- The events `checks`, `review` and `main` are worked out by the client.

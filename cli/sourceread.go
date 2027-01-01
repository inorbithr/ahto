package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/apache/arrow-go/v18/arrow/array"
	ucli "github.com/urfave/cli/v3"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/records"
	"github.com/inorbithr/ahto/src/source"
)

// The commands below read through the source service in this process, the code the MCP
// tools source_get_file, source_get_commit and source_search and the REST routes run, so
// the CLI shows what an agent or a script of the API gets.

// CatCommand returns the "cat" command: a file at a commit, as source_get_file reads it.
func CatCommand() *ucli.Command {
	return &ucli.Command{
		Name:        "cat",
		Usage:       "print a file at a commit",
		Description: "The whole file, as source_get_file reads it. With --start-line, --end-line or --match, only those lines.",
		Category:    "Ask the lake",
		ArgsUsage:   "<path>",
		Flags: []ucli.Flag{repoFlag(), atFlag(),
			&ucli.IntFlag{Name: "start-line", Usage: "the first line to print, from 1"},
			&ucli.IntFlag{Name: "end-line", Usage: "the last line to print, included"},
			&ucli.StringFlag{Name: "match", Usage: "only the lines that match this regular expression (RE2), as grep -n prints them"},
		},
		Action: cat,
	}
}

// ShowCommand returns the "show" command: a commit and its diff.
func ShowCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "show",
		Usage: "print a commit and its diff",
		Description: "The commit's message and files as source_get_commit gives them, then its diff against the first parent as the commit_diff function gives it. " +
			"A commit is an id, a branch, a tag or HEAD; the default is HEAD.",
		Category:  "Ask the lake",
		ArgsUsage: "[commit]",
		Flags: []ucli.Flag{repoFlag(),
			&ucli.StringFlag{Name: "path", Usage: "only the diff of this file or directory"},
			&ucli.IntFlag{Name: "max-bytes", Usage: "the most bytes of diff to print, at most 3 MiB", Value: 1 << 20},
			&ucli.BoolFlag{Name: "no-diff", Usage: "the commit and its files only"},
			outputFlag()},
		Action: show,
	}
}

// SearchCommand returns the "search" command: source_search from the command line.
func SearchCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "search",
		Usage: "find files, symbols, commits, people and code lines",
		Description: "Every word must match, ignoring case, as source_search finds them; foo|bar matches either. " +
			"--path limits files, symbols and code to a file or folder. --kind picks what to find. " +
			"A commit hit is a commit whose message holds the words (fix commits: `search --kind commit fix`). " +
			"To find the commits whose diff added or removed an exact text, call `function call introduced_by text=...` (add `match=regex` for a regular expression).",
		Category:  "Ask the lake",
		ArgsUsage: "<words...>",
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "repo", Usage: "the repository, an id or a name from `ahto repo list`; default every repository"},
			&ucli.StringFlag{Name: "at", Usage: "a commit id, branch or tag to search at; needs one repository"},
			&ucli.StringFlag{Name: "path", Usage: "a file or folder, from the repository root"},
			&ucli.StringSliceFlag{Name: "kind", Usage: "file, symbol, commit, person or code; repeat or separate with commas; default all"},
			&ucli.IntFlag{Name: "limit", Usage: "the most hits of each kind (at most 100)", Value: 8},
			outputFlag()},
		Action: search,
	}
}

// withSource opens the source service over the lake, as the gateway does, and no others.
func withSource(ctx context.Context, cmd *ucli.Command, fn func(*source.Server, *function.Server) error) error {
	return openBackends(ctx, cmd, "commit_diff", fn)
}

func cat(ctx context.Context, cmd *ucli.Command) error {
	if cmd.Args().Len() != 1 {
		return errors.New("cat takes one path")
	}
	return withSource(ctx, cmd, func(src *source.Server, _ *function.Server) error {
		req := &sourcev1.GetFileRequest{Repo: cmd.String("repo"), Commit: cmd.String("at"), Path: cmd.Args().First(), Content: true,
			StartLine: int32(cmd.Int("start-line")), EndLine: int32(cmd.Int("end-line")), Match: cmd.String("match")} //nolint:gosec // line numbers
		w := cmd.Root().Writer
		for {
			out, err := src.GetFile(ctx, req)
			if err != nil {
				return plain(err)
			}
			if out.GetBinary() {
				return fmt.Errorf("%s is a binary file", req.GetPath())
			}
			if t := out.GetText(); t != "" {
				_, _ = fmt.Fprint(w, t)
				if !strings.HasSuffix(t, "\n") {
					_, _ = fmt.Fprintln(w)
				}
			}
			// One answer holds at most 2000 lines: read on from where it stopped.
			if !out.GetTruncated() || out.GetNextStartLine() == 0 {
				return nil
			}
			req.StartLine = out.GetNextStartLine()
		}
	})
}

// showDoc is show as JSON.
type showDoc struct {
	Commit    string   `json:"commit"`
	Tree      string   `json:"tree"`
	Parents   []string `json:"parents"`
	Author    string   `json:"author"`
	Time      string   `json:"time,omitempty"`
	Message   string   `json:"message"`
	Changes   []string `json:"changes"`
	Diff      *string  `json:"diff,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
}

func show(ctx context.Context, cmd *ucli.Command) error {
	if cmd.Args().Len() > 1 {
		return errors.New("show takes at most one commit")
	}
	at := cmd.Args().First()
	repo, err := selectRepo(ctx, cmd)
	if err != nil {
		return err
	}
	return withSource(ctx, cmd, func(src *source.Server, fns *function.Server) error {
		c, err := src.GetCommit(ctx, &sourcev1.GetCommitRequest{Repo: repo, Commit: at})
		if err != nil {
			return plain(err)
		}
		d := showDoc{Commit: c.GetCommit(), Tree: c.GetTree(), Parents: c.GetParents(), Message: c.GetMessage(), Changes: []string{}}
		d.Author = c.GetAuthor().GetName()
		if t := c.GetAuthor().GetTime(); t != nil {
			d.Time = t.AsTime().UTC().Format("2006-01-02T15:04:05Z")
		}
		for _, ch := range c.GetChanges() {
			line := ch.GetStatus() + "\t" + ch.GetPath()
			if ch.Additions != nil && ch.Deletions != nil {
				line += fmt.Sprintf("\t+%d -%d", ch.GetAdditions(), ch.GetDeletions())
			}
			d.Changes = append(d.Changes, line)
		}
		if !cmd.Bool("no-diff") {
			args := map[string]string{"path": cmd.String("path"), "max_bytes": fmt.Sprint(cmd.Int("max-bytes"))}
			rr, err := callRows(ctx, fns, "commit_diff", repo, c.GetCommit(), args)
			if err != nil {
				return plain(err)
			}
			defer rr.Release()
			patch, truncated, err := patchOf(rr)
			if err != nil {
				return err
			}
			d.Diff, d.Truncated = &patch, truncated
		}
		if !textOutput(cmd) {
			return printRecords(cmd, []showDoc{d}, d, table{})
		}
		w := cmd.Root().Writer
		_, _ = fmt.Fprintf(w, "commit %s\nAuthor: %s\nDate:   %s\n", d.Commit, d.Author, records.Dash(d.Time))
		for _, p := range d.Parents {
			_, _ = fmt.Fprintf(w, "Parent: %s\n", p)
		}
		_, _ = fmt.Fprintf(w, "\n%s\n\n", indent(strings.TrimRight(d.Message, "\n")))
		for _, l := range d.Changes {
			_, _ = fmt.Fprintln(w, l)
		}
		if d.Diff != nil {
			_, _ = fmt.Fprintf(w, "\n%s", *d.Diff)
			if d.Truncated {
				_, _ = fmt.Fprintln(w, "... the diff is cut; raise --max-bytes")
			}
		}
		return nil
	})
}

// patchOf is the patch and truncated cells of the one row commit_diff answers.
func patchOf(rr array.RecordReader) (patch string, truncated bool, err error) {
	for rr.Next() {
		rec := rr.RecordBatch()
		if rec.NumRows() == 0 {
			continue
		}
		row := recordRow(rec, 0)
		patch, _ = row["patch"].(string)
		truncated, _ = row["truncated"].(bool)
		return patch, truncated, nil
	}
	if err := rr.Err(); err != nil {
		return "", false, err
	}
	return "", false, errors.New("commit_diff answered no row")
}

var searchKinds = map[string]sourcev1.SearchKind{
	"file": sourcev1.SearchKind_SEARCH_KIND_FILE, "symbol": sourcev1.SearchKind_SEARCH_KIND_SYMBOL,
	"commit": sourcev1.SearchKind_SEARCH_KIND_COMMIT, "person": sourcev1.SearchKind_SEARCH_KIND_PERSON,
	"code": sourcev1.SearchKind_SEARCH_KIND_CODE,
}

func search(ctx context.Context, cmd *ucli.Command) error {
	if cmd.Args().Len() == 0 {
		return errors.New("search takes words: ahto search <words...>")
	}
	req := &sourcev1.SearchRequest{Text: strings.Join(cmd.Args().Slice(), " "), Repo: cmd.String("repo"), Commit: cmd.String("at"),
		Path: cmd.String("path"), Limit: int32(min(cmd.Int("limit"), 100))} //nolint:gosec // clamped
	for _, k := range cmd.StringSlice("kind") {
		for _, name := range strings.Split(k, ",") {
			kind, ok := searchKinds[strings.ToLower(strings.TrimSpace(name))]
			if !ok {
				return fmt.Errorf("--kind %q is not file, symbol, commit, person or code", name)
			}
			req.Kinds = append(req.Kinds, kind)
		}
	}
	return withSource(ctx, cmd, func(src *source.Server, _ *function.Server) error {
		out, err := src.Search(ctx, req)
		if err != nil {
			return plain(err)
		}
		t := table{Header: []string{"KIND", "REPOSITORY", "HIT"}}
		var docs []map[string]any
		for _, g := range out.GetGroups() {
			kind := strings.ToLower(strings.TrimPrefix(g.GetKind().String(), "SEARCH_KIND_"))
			for _, h := range g.GetHits() {
				t.Rows = append(t.Rows, []string{kind, h.GetRepo(), hitLine(h)})
				m := map[string]any{}
				if b, err := protojson.Marshal(proto.Message(h)); err == nil {
					_ = json.Unmarshal(b, &m)
				}
				m["kind"] = kind
				docs = append(docs, m)
			}
		}
		if err := printRecords(cmd, docs, out, t); err != nil {
			return err
		}
		// json carries partial itself; the other formats show hits only.
		if note := partialNote(out.GetGroups()); note != "" && cmd.String("output") != "json" {
			_, _ = fmt.Fprintln(cmd.ErrWriter, note)
		}
		return nil
	})
}

// partialNote names the repositories a search did not get through, the first three and a
// count, and is "" for a whole answer.
func partialNote(groups []*sourcev1.SearchGroup) string {
	what := "the search of code"
	var repos []string
	for _, g := range groups {
		if !g.GetPartial() {
			continue
		}
		if g.GetKind() != sourcev1.SearchKind_SEARCH_KIND_CODE {
			what = "the search"
		}
		repos = append(repos, g.GetPartialRepos()...)
	}
	if len(repos) == 0 {
		return ""
	}
	slices.Sort(repos)
	repos = slices.Compact(repos)
	list := strings.Join(repos[:min(3, len(repos))], ", ")
	if n := len(repos) - 3; n > 0 {
		list += fmt.Sprintf(" and %d more", n)
	}
	return fmt.Sprintf("note: %s did not get through: %s", what, list)
}

// hitLine is one search hit as a line of text.
func hitLine(h *sourcev1.SearchHit) string {
	switch {
	case h.GetFile() != nil:
		return h.GetFile().GetPath()
	case h.GetSymbol() != nil:
		s := h.GetSymbol()
		return fmt.Sprintf("%s:%d %s %s", s.GetPath(), s.GetStartLine(), s.GetKind(), s.GetName())
	case h.GetCommitHit() != nil:
		c := h.GetCommitHit()
		return short(c.GetOid()) + " " + c.GetSubject()
	case h.GetPerson() != nil:
		return fmt.Sprintf("%s (%d commits)", h.GetPerson().GetName(), h.GetPerson().GetCommits())
	case h.GetCode() != nil:
		c := h.GetCode()
		return fmt.Sprintf("%s:%d: %s", c.GetPath(), c.GetLine(), strings.TrimSpace(c.GetText()))
	}
	return ""
}

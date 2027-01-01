package cli

import (
	"context"
	"fmt"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"

	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/parse"
)

// parsedLanguages are the languages this build parses, with their parser and extensions,
// for GetInfo.
func parsedLanguages() []*basev1.ParsedLanguage {
	var out []*basev1.ParsedLanguage
	for _, lang := range parse.Languages() {
		out = append(out, &basev1.ParsedLanguage{Name: lang, Parser: parse.ParserOf(lang), Extensions: parse.ExtensionsOf(lang)})
	}
	return out
}

// noSyntaxNodesFlag is --no-syntax-nodes on crawl and parse.
func noSyntaxNodesFlag() ucli.Flag {
	return &ucli.BoolFlag{Name: "no-syntax-nodes", Usage: "leave the raw syntax tree (syntax_nodes, lake.parse.syntax_nodes) out for this run; the other parsing tables are written"}
}

// ParseCommand returns the "parse" command: the parse stage alone, which fills symbols,
// imports, symbol_refs, calls, comments, syntax_nodes and parse_status from the blobs
// of every language ahto parses (parse.Languages) that no run parsed yet, or an older
// parse.Version parsed (atlas/rfc/0004). --rebuild parses every such blob again. A crawl runs
// it too.
func ParseCommand() *ucli.Command {
	return &ucli.Command{
		Name:        "parse",
		Usage:       "parse the source files a crawl has not parsed yet",
		Description: "Go and the tree-sitter languages go into the parsing tables. Files an older ahto parsed are parsed again; --rebuild parses them all.",
		Category:    "Look after the lake",
		Flags: []ucli.Flag{
			&ucli.StringSliceFlag{Name: "repo", Usage: "a repository, an id or a name from `ahto repo list`; repeat for more; default every repository"},
			noSyntaxNodesFlag(),
			&ucli.BoolFlag{Name: "rebuild", Usage: "parse every source file again, whatever ahto version parsed it, and drop the old rows: after a crash, on a lake that looks wrong, or to write the parsing tables anew"},
			&ucli.DurationFlag{Name: "lock-timeout", Usage: "how long to wait for another ahto process writing the lake (lake.lock_timeout)"},
			outputFlag(),
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			cfg, _ := config.FromContext[Settings](ctx)
			if cmd.IsSet("lock-timeout") {
				cfg.Lake.LockTimeout = cmd.Duration("lock-timeout")
			}
			l, err := lake.Open(ctx, cfg.Lake, lake.Write)
			if err != nil {
				return err
			}
			defer func() { _ = l.Close() }()
			// A long run publishes slice by slice and gives the write lock back between
			// slices. A writer that waits for it polls every 1 to 20 ms (filelock), so the
			// gap lasts lockGap; the run then takes the lock again in its turn, waiting up
			// to the lock timeout (a minute when none is set) behind the writer that got it.
			between := func(ctx context.Context) (*lake.Lake, error) {
				if err := l.Close(); err != nil {
					return nil, err
				}
				select {
				case <-time.After(lockGap):
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				again := cfg.Lake
				if again.LockTimeout <= 0 {
					again.LockTimeout = time.Minute
				}
				next, err := lake.Open(ctx, again, lake.Write)
				if err != nil {
					return nil, err
				}
				l = next
				return l, nil
			}
			o := parse.RunOptions{Between: between, NoSyntaxNodes: cmd.Bool("no-syntax-nodes"), Rebuild: cmd.Bool("rebuild")}
			if names := cmd.StringSlice("repo"); len(names) > 0 {
				c, err := crawl.LoadCatalog(l)
				if err != nil {
					return err
				}
				for _, n := range names {
					row, err := c.Find(n)
					if err != nil {
						return fmt.Errorf("--repo: %w", err)
					}
					o.Repos = append(o.Repos, row.RepoID)
				}
			}
			// The parse shows on stderr as it runs, the same line a crawl's parse stage shows.
			view := newCrawlView(cmd.Root().ErrWriter)
			o.Progress = func(done, total int64) {
				view.report(crawl.Progress{Stage: crawl.StageParse, Done: done, Total: total, Detail: "files"})
			}
			st, err := parse.Run(ctx, l, o)
			view.close()
			if err != nil {
				return err
			}
			return printParseStats(cmd, st)
		},
	}
}

// lockGap is how long ahto parse leaves the write lock free between slices: long enough
// for a waiting writer to poll for it (filelock polls every 1 to 20 ms).
const lockGap = 100 * time.Millisecond

// printParseStats prints what a parse run did: a line of counts, then the rows written
// per table.
func printParseStats(cmd *ucli.Command, st parse.Stats) error {
	t := table{Header: []string{"FIELD", "VALUE"}, Rows: [][]string{
		{"blobs", fmt.Sprint(st.Blobs)}, {"parsed", fmt.Sprint(st.Parsed)},
		{"syntax_errors", fmt.Sprint(st.SyntaxErrors)}, {"skipped", fmt.Sprint(st.Skipped)}, {"reparsed", fmt.Sprint(st.Reparsed)},
		{"bytes", fmt.Sprint(st.Bytes)}, {"syntax_nodes", fmt.Sprint(st.SyntaxNodes)},
		{"took", st.Duration.Round(time.Millisecond).String()},
	}}
	for _, name := range lake.ParseTables {
		if n, ok := st.Rows[name]; ok {
			t.Rows = append(t.Rows, []string{"rows " + name, fmt.Sprint(n)})
		}
	}
	return printRecords(cmd, []parse.Stats{st}, st, t)
}

// astDoc is the syntax tree of one file as inspect --ast prints it, the same fields as
// GetSyntax answers.
type astDoc struct {
	Commit string    `json:"commit"`
	Path   string    `json:"path"`
	Blob   string    `json:"blob"`
	Parser string    `json:"parser"`
	Status string    `json:"status"`
	Error  string    `json:"error,omitempty"`
	Stored bool      `json:"stored"`
	Nodes  []astNode `json:"nodes"`
}

type astNode struct {
	Kind   string  `json:"kind"`
	Parent int32   `json:"parent"`
	Depth  int32   `json:"depth"`
	Start  int32   `json:"start"`
	End    int32   `json:"end"`
	Name   *string `json:"name,omitempty"`
}

// inspectAST prints the syntax tree of the source file arg names, <ref>:<path>: from
// syntax_nodes when the lake holds it, else parsed now from the mirror.
func inspectAST(ctx context.Context, cmd *ucli.Command, arg string) error {
	rev, p, ok := strings.Cut(arg, ":")
	if !ok || rev == "" || p == "" {
		return fmt.Errorf("--ast takes <ref>:<path>, such as HEAD:main.go; got %q", arg)
	}
	s, err := openScope(ctx, cmd)
	if err != nil {
		return err
	}
	defer s.close()
	o, err := s.repo.Resolve(ctx, rev, p)
	if err != nil {
		return err
	}
	if o.Kind != "file" && o.Kind != "exec" {
		return fmt.Errorf("%s at %s is a %s, not a file", o.Path, o.Commit, o.Kind)
	}
	lang := parse.LanguageOf(o.Path)
	if lang == "" {
		return fmt.Errorf("%s is not in a language ahto parses (%s)", o.Path, strings.Join(parse.Languages(), ", "))
	}
	syn, err := parse.Load(ctx, s.engine, o.OID, lang, 0, 0, func() ([]byte, error) { return s.blob(ctx, o.OID) })
	if err != nil {
		return err
	}
	d := astDoc{Commit: string(o.Commit), Path: o.Path, Blob: o.OID, Parser: syn.Parser, Status: syn.Status,
		Error: syn.Error, Stored: syn.Stored, Nodes: make([]astNode, len(syn.Nodes))}
	t := table{Header: []string{"NODE", "PARENT", "KIND", "START", "END", "NAME"}}
	for i, n := range syn.Nodes {
		d.Nodes[i] = astNode{Kind: n.Kind, Parent: n.Parent, Depth: n.Depth, Start: n.Start, End: n.End}
		if n.HasName {
			d.Nodes[i].Name = &n.Name
		}
		t.Rows = append(t.Rows, []string{fmt.Sprint(i), fmt.Sprint(n.Parent), strings.Repeat("  ", int(n.Depth)) + n.Kind,
			fmt.Sprint(n.Start), fmt.Sprint(n.End), fmt.Sprintf("%q", n.Name)})
		if !n.HasName {
			t.Rows[i][5] = ""
		}
	}
	if cmd.String("output") != "text" {
		return printRecords(cmd, d.Nodes, d, t)
	}
	head := table{Header: []string{"FIELD", "VALUE"}, Rows: [][]string{
		{"commit", d.Commit}, {"path", d.Path}, {"blob", d.Blob}, {"parser", d.Parser},
		{"status", d.Status}, {"stored", fmt.Sprint(d.Stored)},
	}}
	if d.Error != "" {
		head.Rows = append(head.Rows, []string{"error", d.Error})
	}
	if err := printRecords(cmd, nil, nil, head); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(cmd.Root().Writer); err != nil {
		return err
	}
	return printRecords(cmd, nil, nil, t)
}

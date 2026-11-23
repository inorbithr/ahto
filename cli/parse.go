package cli

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"

	"github.com/0x19/ahto/src/config"
	"github.com/0x19/ahto/src/crawl"
	"github.com/0x19/ahto/src/git"
	"github.com/0x19/ahto/src/lake"
	"github.com/0x19/ahto/src/parse"
)

// noSyntaxNodesFlag is --no-syntax-nodes on crawl and parse.
func noSyntaxNodesFlag() ucli.Flag {
	return &ucli.BoolFlag{Name: "no-syntax-nodes", Usage: "leave the raw syntax tree (syntax_nodes, lake.parse.syntax_nodes) out for this run; the other parsing tables are written"}
}

// ParseCommand returns the "parse" command: the parse stage alone, which fills symbols,
// imports, symbol_refs, calls, comments, syntax_nodes and parse_status from the Go blobs
// that no run parsed yet, or an older parse.Version parsed (atlas/rfc/0004, Built (Phase 3
// for Go)). --rebuild parses every Go blob again. A crawl runs it too.
func ParseCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "parse",
		Usage: "parse the Go files of the lake that are not parsed yet, or that an older ahto parsed, into the parsing tables",
		Flags: []ucli.Flag{
			&ucli.StringSliceFlag{Name: "repo", Usage: "a repository, an id or a name from `ahto repo list`; repeat for more; default every repository"},
			noSyntaxNodesFlag(),
			&ucli.BoolFlag{Name: "rebuild", Usage: "parse every Go file again, whatever ahto version parsed it, and drop the old rows: after a crash, on a lake that looks wrong, or to write the parsing tables anew"},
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
			o := parse.RunOptions{NoSyntaxNodes: cmd.Bool("no-syntax-nodes"), Rebuild: cmd.Bool("rebuild")}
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
			st, err := parse.Run(ctx, l, o)
			if err != nil {
				return err
			}
			return printParseStats(cmd, st)
		},
	}
}

// runParse is the parse stage of a crawl: a failure leaves the parsing tables behind
// the crawl, and ahto parse catches them up.
func runParse(ctx context.Context, cmd *ucli.Command, l *lake.Lake) {
	st, err := parse.Run(ctx, l, parse.RunOptions{NoSyntaxNodes: cmd.Bool("no-syntax-nodes")})
	if err != nil {
		log.Warn().Err(err).Msg("crawl: parsing the Go files failed; run ahto parse")
		return
	}
	if st.Parsed > 0 || st.Skipped > 0 {
		log.Info().Int64("parsed", st.Parsed).Int64("syntax_errors", st.SyntaxErrors).Int64("skipped", st.Skipped).
			Int64("bytes", st.Bytes).Dur("took", st.Duration).Msg("crawl: parsed the new Go files")
	}
}

// printParseStats prints what a parse run did: a line of counts, then the rows written
// per table.
func printParseStats(cmd *ucli.Command, st parse.Stats) error {
	t := table{header: []string{"FIELD", "VALUE"}, rows: [][]string{
		{"blobs", fmt.Sprint(st.Blobs)}, {"parsed", fmt.Sprint(st.Parsed)},
		{"syntax_errors", fmt.Sprint(st.SyntaxErrors)}, {"skipped", fmt.Sprint(st.Skipped)}, {"reparsed", fmt.Sprint(st.Reparsed)},
		{"bytes", fmt.Sprint(st.Bytes)}, {"syntax_nodes", fmt.Sprint(st.SyntaxNodes)},
		{"took", st.Duration.Round(time.Millisecond).String()},
	}}
	for _, name := range lake.ParseTables {
		if n, ok := st.Rows[name]; ok {
			t.rows = append(t.rows, []string{"rows " + name, fmt.Sprint(n)})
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

// inspectAST prints the syntax tree of the Go file arg names, <ref>:<path>: from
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
	if !parse.Supported(o.Path) {
		return fmt.Errorf("%s is not a Go file; ahto parses Go only", o.Path)
	}
	syn, err := parse.Load(ctx, s.engine, o.OID, func() ([]byte, error) {
		dir, err := s.lake.MirrorDir(s.repo.Row.RepoID)
		if err != nil {
			return nil, err
		}
		runner, err := git.NewRunner(s.lake.Settings().Git, git.Target{})
		if err != nil {
			return nil, err
		}
		return runner.Run(ctx, dir, nil, "cat-file", "blob", o.OID)
	})
	if err != nil {
		return err
	}
	d := astDoc{Commit: string(o.Commit), Path: o.Path, Blob: o.OID, Parser: syn.Parser, Status: syn.Status,
		Error: syn.Error, Stored: syn.Stored, Nodes: make([]astNode, len(syn.Nodes))}
	t := table{header: []string{"NODE", "PARENT", "KIND", "START", "END", "NAME"}}
	for i, n := range syn.Nodes {
		d.Nodes[i] = astNode{Kind: n.Kind, Parent: n.Parent, Depth: n.Depth, Start: n.Start, End: n.End}
		if n.HasName {
			d.Nodes[i].Name = &n.Name
		}
		t.rows = append(t.rows, []string{fmt.Sprint(i), fmt.Sprint(n.Parent), strings.Repeat("  ", int(n.Depth)) + n.Kind,
			fmt.Sprint(n.Start), fmt.Sprint(n.End), fmt.Sprintf("%q", n.Name)})
		if !n.HasName {
			t.rows[i][5] = ""
		}
	}
	if cmd.String("output") != "text" {
		return printRecords(cmd, d.Nodes, d, t)
	}
	head := table{header: []string{"FIELD", "VALUE"}, rows: [][]string{
		{"commit", d.Commit}, {"path", d.Path}, {"blob", d.Blob}, {"parser", d.Parser},
		{"status", d.Status}, {"stored", fmt.Sprint(d.Stored)},
	}}
	if d.Error != "" {
		head.rows = append(head.rows, []string{"error", d.Error})
	}
	if err := printRecords(cmd, nil, nil, head); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(cmd.Root().Writer); err != nil {
		return err
	}
	return printRecords(cmd, nil, nil, t)
}

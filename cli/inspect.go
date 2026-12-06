package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/records"
)

// InspectCommand returns the "inspect" command: one commit, tree, blob or tag of the
// lake with what points out of it, like `git cat-file -p` (atlas/rfc/0004, CLI).
func InspectCommand() *ucli.Command {
	return &ucli.Command{
		Name:        "inspect",
		Usage:       "show one commit, tree, blob or tag",
		Description: "Name it by its full object id, HEAD or a ref of the last snapshot. --ast <ref>:<path> prints the syntax tree of a source file.",
		Category:    "Ask the lake",
		ArgsUsage:   "<object id or ref> | --ast <ref>:<path>",
		Flags: []ucli.Flag{repoFlag(), outputFlag(), &ucli.StringFlag{
			Name: "ast", Usage: "the syntax tree of a source file in a language ahto parses, <ref>:<path>, such as HEAD:main.go",
		}},
		Action: inspect,
	}
}

// objectTables is the table and key column of each kind of object.
var objectTables = map[string][2]string{
	"commit": {"commits", "commit_oid"}, "tag": {"tags", "tag_oid"},
	"tree": {"trees", "tree_oid"}, "blob": {"blobs", "blob_oid"},
}

// entryDoc is a tree entry as inspect prints it.
type entryDoc struct {
	Mode string  `json:"mode"`
	Kind string  `json:"kind"`
	OID  string  `json:"oid"`
	Name *string `json:"name"`
}

// objectDoc is an object as inspect prints it: its row, the parents of a commit, the
// entries of a tree, and the paths and the text (blob_contents) of a blob.
type objectDoc struct {
	Kind    string         `json:"kind"`
	OID     string         `json:"oid"`
	Object  map[string]any `json:"object"`
	Parents []string       `json:"parents,omitempty"`
	Entries []entryDoc     `json:"entries,omitempty"`
	Paths   []string       `json:"paths,omitempty"`
	Text    *string        `json:"text,omitempty"`
}

func inspect(ctx context.Context, cmd *ucli.Command) error {
	if a := cmd.String("ast"); a != "" {
		if cmd.Args().Len() != 0 {
			return errors.New("inspect --ast takes no other argument")
		}
		return inspectAST(ctx, cmd, a)
	}
	if cmd.Args().Len() != 1 {
		return errors.New("inspect takes one object id or ref")
	}
	arg := cmd.Args().First()
	_, _, perr := git.ParseOID(arg)
	if perr == nil && cmd.String("repo") == "" {
		// Objects are global: an id needs no repository.
		return withEngine(ctx, func(_ []*lake.Lake, e *query.Engine) error {
			return printObject(ctx, cmd, e, git.OID(strings.ToLower(arg)))
		})
	}
	s, err := openScope(ctx, cmd)
	if err != nil {
		return err
	}
	defer s.close()
	var o git.OID
	switch ok := false; {
	case arg == "HEAD":
		o, err = s.repo.Head(ctx, "commit")
	case perr == nil:
		o = git.OID(strings.ToLower(arg))
	default:
		if o, ok, err = s.repo.Ref(ctx, arg, false); err == nil && !ok {
			err = fmt.Errorf("%q is not a ref of the last snapshot of %s nor a full object id", arg, s.repo.Row.DisplayName)
		}
	}
	if err != nil {
		return err
	}
	return printObject(ctx, cmd, s.engine, o)
}

// printObject prints object o.
func printObject(ctx context.Context, cmd *ucli.Command, e *query.Engine, o git.OID) error {
	var q []string
	for kind, t := range objectTables {
		q = append(q, fmt.Sprintf("SELECT '%s' FROM %s WHERE %s = $1", kind, t[0], t[1]))
	}
	res, err := e.SQL(ctx, strings.Join(q, " UNION ALL ")+" LIMIT 1", string(o))
	if err != nil {
		return err
	}
	if len(res.Rows) == 0 {
		return fmt.Errorf("object %s %w", o, query.ErrNotInLake)
	}
	d := objectDoc{Kind: res.Rows[0][0].(string), OID: string(o), Object: map[string]any{}}
	t := objectTables[d.Kind]
	if res, err = e.SQL(ctx, fmt.Sprintf("SELECT * FROM %s WHERE %s = ? LIMIT 1", t[0], t[1]), string(o)); err != nil {
		return err
	}
	out := table{Header: []string{"FIELD", "VALUE"}, Rows: [][]string{{"kind", d.Kind}}}
	for i, c := range res.Columns {
		d.Object[c] = res.Rows[0][i]
		out.Rows = append(out.Rows, []string{c, records.Cell(res.Rows[0][i])})
	}
	switch d.Kind {
	case "commit":
		if res, err = e.SQL(ctx, "SELECT parent_oid FROM commit_parents WHERE commit_oid = ? ORDER BY idx", string(o)); err != nil {
			return err
		}
		for _, r := range res.Rows {
			d.Parents = append(d.Parents, r[0].(string))
			out.Rows = append(out.Rows, []string{"parent", r[0].(string)})
		}
	case "tree":
		if res, err = e.SQL(ctx, "SELECT mode, kind, target_oid, name, name_raw FROM tree_entries WHERE tree_oid = ? ORDER BY name, name_raw", string(o)); err != nil {
			return err
		}
		for _, r := range res.Rows {
			en := entryDoc{Mode: r[0].(string), Kind: r[1].(string), OID: r[2].(string), Name: optText(r[3])}
			d.Entries = append(d.Entries, en)
			name := records.Cell(r[3])
			if en.Name == nil {
				name = records.Cell(r[4])
			}
			out.Rows = append(out.Rows, []string{"entry", en.Mode + " " + en.Kind + " " + en.OID + " " + name})
		}
	case "blob":
		if res, err = e.SQL(ctx, "SELECT DISTINCT path FROM file_versions WHERE blob_oid = ? AND path IS NOT NULL ORDER BY path", string(o)); err != nil {
			return err
		}
		for _, r := range res.Rows {
			d.Paths = append(d.Paths, r[0].(string))
			out.Rows = append(out.Rows, []string{"path", r[0].(string)})
		}
		if res, err = e.SQL(ctx, "SELECT text FROM blob_contents WHERE blob_oid = ? LIMIT 1", string(o)); err != nil {
			return err
		}
		if len(res.Rows) > 0 {
			d.Text = optText(res.Rows[0][0])
		}
	}
	if cmd.String("output") != "text" || d.Text == nil {
		if d.Text != nil {
			out.Rows = append(out.Rows, []string{"text", *d.Text})
		}
		return printRecords(cmd, []objectDoc{d}, d, out)
	}
	// The text of a blob follows the fields as it is, after a blank line.
	if err := printRecords(cmd, nil, nil, out); err != nil {
		return err
	}
	_, err = fmt.Fprintf(cmd.Root().Writer, "\n%s", *d.Text)
	return err
}

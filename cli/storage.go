package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/forge"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/records"
)

// StorageCommand returns the "storage" command group (atlas/rfc/0004, CLI and
// Compaction and gc).
func StorageCommand() *ucli.Command {
	return &ucli.Command{
		Name:     "storage",
		Usage:    "look after the lake on disk",
		Category: "Lake",
		Commands: []*ucli.Command{
			{
				Name: "status", Usage: "the lake's manifest, tables, files and mirror sizes",
				Flags: []ucli.Flag{outputFlag()}, Action: storageStatus,
			},
			{
				Name:        "compact",
				Usage:       "rewrite tables into fewer files sorted by key",
				Description: "With no table, every table with more than --min-files files.",
				ArgsUsage:   "[table...]",
				Flags: []ucli.Flag{
					outputFlag(),
					&ucli.IntFlag{Name: "min-files", Value: query.CompactMinFiles, Usage: "with no table named, compact the tables with more files than this"},
				},
				Action: storageCompact,
			},
			{
				Name: "gc", Usage: "drop what only removed repositories use", Description: "Takes out the rows and objects of removed repositories that no other repository reaches.",
				Flags: []ucli.Flag{outputFlag()}, Action: storageGC,
			},
			{
				Name: "derive", Usage: "bring the read models up to date", Description: "The read models are tree_files and path_changes. A crawl runs this after it publishes.",
				Flags: []ucli.Flag{outputFlag()}, Action: storageDerive,
			},
			{
				Name:        "repair",
				Usage:       "decode identity lines an older crawl kept as raw bytes",
				Description: "An older crawl kept author, committer and tagger lines that are not UTF-8 only as raw bytes. This decodes them into names, emails and times.",
				Flags:       []ucli.Flag{outputFlag()}, Action: storageRepair,
			},
			{
				Name:        "logins",
				Usage:       "ask GitHub which account each author email belongs to",
				Description: "One commit per author email is enough. Needs GH_TOKEN or GITHUB_TOKEN. A sync does this after it derives.",
				Flags:       []ucli.Flag{outputFlag()}, Action: storageLogins,
			},
			{
				Name: "verify", Usage: "check the manifest against the files on disk", Description: "Also checks their row counts and the seen indexes.",
				Flags: []ucli.Flag{outputFlag()}, Action: storageVerify,
			},
		},
	}
}

// printRewritten prints the tables compaction or gc rewrote.
func printRewritten(cmd *ucli.Command, ws []query.Rewritten, doc any) error {
	t := table{Header: []string{"TABLE", "FILES BEFORE", "FILES AFTER", "ROWS BEFORE", "ROWS AFTER", "BYTES BEFORE", "BYTES AFTER"}}
	for _, w := range ws {
		t.Rows = append(t.Rows, []string{w.Table, fmt.Sprint(w.FilesBefore), fmt.Sprint(w.FilesAfter),
			fmt.Sprint(w.RowsBefore), fmt.Sprint(w.RowsAfter), fmt.Sprint(w.BytesBefore), fmt.Sprint(w.BytesAfter)})
	}
	return printRecords(cmd, ws, doc, t)
}

func storageCompact(ctx context.Context, cmd *ucli.Command) error {
	l, err := openLake(ctx, lake.Write)
	if err != nil {
		return err
	}
	defer func() { _ = l.Close() }()
	ws, err := query.Compact(ctx, l, cmd.Args().Slice(), cmd.Int("min-files"), 0)
	if err != nil {
		return err
	}
	if len(ws) == 0 && cmd.String("output") == "text" {
		_, err := fmt.Fprintf(cmd.Root().Writer, "no table has more than %d files; name a table to compact it anyway\n", cmd.Int("min-files"))
		return err
	}
	if ws == nil {
		ws = []query.Rewritten{}
	}
	return printRewritten(cmd, ws, nil)
}

func storageDerive(ctx context.Context, cmd *ucli.Command) error {
	l, err := openLake(ctx, lake.Write)
	if err != nil {
		return err
	}
	defer func() { _ = l.Close() }()
	ds, err := query.Derive(ctx, l)
	if err != nil {
		return err
	}
	t := table{Header: []string{"TABLE", "ROWS WRITTEN", "REBUILT"}}
	for _, d := range ds {
		t.Rows = append(t.Rows, []string{d.Table, fmt.Sprint(d.Rows), fmt.Sprint(d.Rebuilt)})
	}
	return printRecords(cmd, ds, nil, t)
}

func storageRepair(ctx context.Context, cmd *ucli.Command) error {
	l, err := openLake(ctx, lake.Write)
	if err != nil {
		return err
	}
	defer func() { _ = l.Close() }()
	r, err := query.RepairIdents(ctx, l)
	if err != nil {
		return err
	}
	if r.Tables == nil {
		r.Tables = []query.Rewritten{}
	}
	t := table{Header: []string{"TABLE", "ROWS BEFORE", "ROWS AFTER", "FILES BEFORE", "FILES AFTER"}}
	for _, w := range r.Tables {
		t.Rows = append(t.Rows, []string{w.Table, fmt.Sprint(w.RowsBefore), fmt.Sprint(w.RowsAfter), fmt.Sprint(w.FilesBefore), fmt.Sprint(w.FilesAfter)})
	}
	if textOutput(cmd) {
		_, _ = fmt.Fprintf(cmd.Root().Writer, "repaired %d commits and %d tags\n", r.Commits, r.Tags)
	}
	return printRecords(cmd, r, nil, t)
}

func storageLogins(ctx context.Context, cmd *ucli.Command) error {
	f := &forge.Client{}
	if !f.HasToken() {
		return fmt.Errorf("storage logins: %w: set GH_TOKEN or GITHUB_TOKEN", forge.ErrNoToken)
	}
	l, err := openLake(ctx, lake.Write)
	if err != nil {
		return err
	}
	defer func() { _ = l.Close() }()
	res, err := query.ResolveLogins(ctx, l, f.CommitLogins)
	t := table{Header: []string{"REPOSITORY", "ASKED", "LINKED", "UNLINKED"}}
	for _, r := range res {
		t.Rows = append(t.Rows, []string{r.Repo, fmt.Sprint(r.Asked), fmt.Sprint(r.Linked), fmt.Sprint(r.Unlinked)})
	}
	if perr := printRecords(cmd, res, nil, t); perr != nil && err == nil {
		err = perr
	}
	return err
}

func storageGC(ctx context.Context, cmd *ucli.Command) error {
	l, err := openLake(ctx, lake.Write)
	if err != nil {
		return err
	}
	defer func() { _ = l.Close() }()
	c, err := query.GC(ctx, l)
	if err != nil {
		return err
	}
	if c.Tables == nil {
		c.Tables = []query.Rewritten{}
	}
	if cmd.String("output") != "text" {
		return printRewritten(cmd, c.Tables, c)
	}
	w := cmd.Root().Writer
	if len(c.Repos) == 0 {
		_, err := io.WriteString(w, "no removed repository; nothing to collect\n")
		return err
	}
	_, _ = fmt.Fprintf(w, "forgot %d removed repositories; dropped %d snapshots, %d commits, %d trees, %d blobs, %d tags\n\n",
		len(c.Repos), c.Dropped["snapshots"], c.Dropped["commits"], c.Dropped["trees"], c.Dropped["blobs"], c.Dropped["tags"])
	return printRewritten(cmd, c.Tables, nil)
}

func storageVerify(ctx context.Context, cmd *ucli.Command) error {
	l, err := openLake(ctx, lake.Read)
	if err != nil {
		return err
	}
	defer func() { _ = l.Close() }()
	c := l.Verify()
	p, err := query.VerifySeen(ctx, l)
	if err != nil {
		return err
	}
	c.Problems = append(c.Problems, p...)
	if c.Problems == nil {
		c.Problems = []string{}
	}
	if cmd.String("output") != "text" {
		t := table{Header: []string{"PROBLEM"}}
		for _, s := range c.Problems {
			t.Rows = append(t.Rows, []string{s})
		}
		if err := printRecords(cmd, c.Problems, c, t); err != nil {
			return err
		}
	} else {
		w := cmd.Root().Writer
		_, _ = fmt.Fprintf(w, "%d files, %d rows, %d seen indexes with %d ids\n", c.Files, c.Rows, c.Seen, c.SeenIDs)
		for _, s := range c.Problems {
			_, _ = fmt.Fprintln(w, "problem:", s)
		}
	}
	if len(c.Problems) > 0 {
		return fmt.Errorf("storage verify found %d problems", len(c.Problems))
	}
	return nil
}

// storageDoc is storage status as JSON.
type storageDoc struct {
	Dir           string        `json:"dir"`
	LakeID        string        `json:"lake_id"`
	SchemaVersion int           `json:"schema_version"`
	ManifestSeq   int64         `json:"manifest_seq"`
	Updated       string        `json:"updated,omitempty"`
	Repositories  int           `json:"repositories"`
	Removed       int           `json:"removed"`
	Files         int           `json:"files"`
	TableBytes    int64         `json:"table_bytes"`
	SeenBytes     int64         `json:"seen_bytes"`
	MirrorBytes   int64         `json:"mirror_bytes"`
	Tables        []query.Table `json:"tables"`
}

func storageStatus(ctx context.Context, cmd *ucli.Command) error {
	l, err := openLake(ctx, lake.Read)
	if err != nil {
		return err
	}
	defer func() { _ = l.Close() }()
	m := l.Current()
	d := storageDoc{Dir: l.Dir(), LakeID: m.LakeID, SchemaVersion: m.SchemaVersion, ManifestSeq: m.Seq, Tables: query.Tables(m)}
	if m.CreatedTS > 0 {
		d.Updated = time.UnixMicro(m.CreatedTS).UTC().Format(time.RFC3339)
	}
	for id, st := range m.Repos {
		if st.Removed {
			d.Removed++
			continue
		}
		d.Repositories++
		if dir, err := l.MirrorDir(id); err == nil {
			d.MirrorBytes += dirBytes(dir)
		}
	}
	for _, t := range d.Tables {
		d.Files += t.Files
		d.TableBytes += t.Bytes
	}
	for _, name := range m.Seen {
		if fi, err := os.Stat(filepath.Join(l.Dir(), filepath.FromSlash(name))); err == nil {
			d.SeenBytes += fi.Size()
		}
	}
	t := table{Header: []string{"TABLE", "FILES", "ROWS", "BYTES"}}
	for _, tb := range d.Tables {
		t.Rows = append(t.Rows, []string{tb.Name, fmt.Sprint(tb.Files), fmt.Sprint(tb.Rows), fmt.Sprint(tb.Bytes)})
	}
	if cmd.String("output") != "text" {
		return printRecords(cmd, d.Tables, d, t)
	}
	w := cmd.Root().Writer
	info := table{Header: []string{"lake", d.Dir}, Rows: [][]string{
		{"lake id", d.LakeID},
		{"schema version", fmt.Sprint(d.SchemaVersion)},
		{"manifest", fmt.Sprintf("%d, written %s", d.ManifestSeq, records.Dash(d.Updated))},
		{"repositories", fmt.Sprintf("%d, %d removed", d.Repositories, d.Removed)},
		{"table files", fmt.Sprintf("%d files, %d bytes", d.Files, d.TableBytes)},
		{"seen index", fmt.Sprintf("%d bytes", d.SeenBytes)},
		{"mirrors", fmt.Sprintf("%d bytes", d.MirrorBytes)},
	}}
	if err := writeTable(w, info); err != nil {
		return err
	}
	_, _ = io.WriteString(w, "\n")
	return writeTable(w, t)
}

// dirBytes is the size of the regular files under dir; it does not follow symlinks.
func dirBytes(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, e os.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() {
			if fi, err := e.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

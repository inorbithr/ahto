package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	ucli "github.com/urfave/cli/v3"

	"github.com/0x19/ahto/src/lake"
	"github.com/0x19/ahto/src/query"
)

// StorageCommand returns the "storage" command group; Phase 1 has status only
// (atlas/rfc/0004, CLI).
func StorageCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "storage",
		Usage: "the lake on disk",
		Commands: []*ucli.Command{{
			Name: "status", Usage: "the lake's manifest, tables, files and mirror sizes",
			Flags: []ucli.Flag{outputFlag()}, Action: storageStatus,
		}},
	}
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
	t := table{header: []string{"TABLE", "FILES", "ROWS", "BYTES"}}
	for _, tb := range d.Tables {
		t.rows = append(t.rows, []string{tb.Name, fmt.Sprint(tb.Files), fmt.Sprint(tb.Rows), fmt.Sprint(tb.Bytes)})
	}
	if cmd.String("output") != "text" {
		return printRecords(cmd, d.Tables, d, t)
	}
	w := cmd.Root().Writer
	info := table{header: []string{"lake", d.Dir}, rows: [][]string{
		{"lake id", d.LakeID},
		{"schema version", fmt.Sprint(d.SchemaVersion)},
		{"manifest", fmt.Sprintf("%d, written %s", d.ManifestSeq, dash(d.Updated))},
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

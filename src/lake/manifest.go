package lake

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/inorbithr/ahto/src/internal/digest"
	"github.com/inorbithr/ahto/src/lake/lakedir"
)

// Format is the version of the lake's layout and manifest documents.
const Format = 1

// File is one published data file of a table.
type File struct {
	// Path is the file's name inside the lake, under data/<table>/.
	Path string `json:"path"`
	// Rows is the number of rows in the file.
	Rows int64 `json:"rows"`
	// Bytes is the file's size.
	Bytes int64 `json:"bytes"`
}

// RepoState is what the lake knows about one repository between crawls.
type RepoState struct {
	// LastSnapshot is the id of the repository's latest snapshot.
	LastSnapshot string `json:"last_snapshot,omitempty"`
	// CompleteTips are the published tips whose whole history is in the lake; a later
	// crawl lists only the objects not reachable from them.
	CompleteTips []string `json:"complete_tips,omitempty"`
	// Diffed is whether every commit under CompleteTips has its changes rows. It is false
	// on a repository an ahto without the diff step crawled; the next crawl then lists the
	// whole history again and diffs the commits the lake has not diffed.
	Diffed bool `json:"diffed,omitempty"`
	// Removed marks a repository that repo rm took out; views hide it.
	Removed bool `json:"removed,omitempty"`
}

// Manifest names every published file of the lake at one sequence number. The file
// manifest/current names the current one; publishing a run writes the next.
type Manifest struct {
	Format        int    `json:"format"`
	SchemaVersion int    `json:"schema_version"`
	LakeID        string `json:"lake_id"`
	Seq           int64  `json:"seq"`
	ParentSeq     int64  `json:"parent_seq"`
	// CreatedTS is when the manifest was written, in microseconds since 1970 UTC.
	CreatedTS int64    `json:"created_ts"`
	RunIDs    []string `json:"run_ids,omitempty"`
	// Tables maps a table name to its files.
	Tables map[string][]File `json:"tables"`
	// Seen maps "<kind>-<format>", for example "commit-sha1", to its seen index file.
	Seen map[string]string `json:"seen"`
	// Repos maps a repository id to its state.
	Repos map[string]RepoState `json:"repos"`
	// Functions maps a derived table (fn_<name>) to the version of the function that
	// wrote it and its seen index (the module's and its input and output's), so a new
	// version starts the table over.
	Functions map[string]string `json:"functions,omitempty"`
	// Checksum is "sha256:" and the hex SHA-256 of the document with this field empty.
	Checksum string `json:"checksum"`
}

// Files returns the paths of the table's files, in publish order.
func (m Manifest) Files(table string) []string {
	var out []string
	for _, f := range m.Tables[table] {
		out = append(out, f.Path)
	}
	return out
}

// Rows is the number of rows of a table.
func (m Manifest) Rows(table string) int64 {
	var n int64
	for _, f := range m.Tables[table] {
		n += f.Rows
	}
	return n
}

// Derived is the derived tables (fn_<name>, written by functions) that have files, sorted.
// Their columns come from the function's manifest, so they are not in Tables.
func (m Manifest) Derived() []string {
	var out []string
	for t, fs := range m.Tables {
		if strings.HasPrefix(t, DerivedPrefix) && len(fs) > 0 {
			out = append(out, t)
		}
	}
	slices.Sort(out)
	return out
}

// DerivedOf is the derived tables of every manifest in ms, sorted, each once. It is the one
// union of the derived tables of several lakes (query.Engine.Derived and query.Tables).
func DerivedOf(ms ...Manifest) []string {
	var out []string
	for _, m := range ms {
		out = append(out, m.Derived()...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// DerivedPrefix starts the name of every table a function writes.
const DerivedPrefix = "fn_"

// Names is every data file and seen index the manifest refers to, lake-relative.
func (m Manifest) Names() []string { return m.names() }

// names is every lake file the manifest refers to.
func (m Manifest) names() []string {
	var out []string
	for _, fs := range m.Tables {
		for _, f := range fs {
			out = append(out, f.Path)
		}
	}
	for _, s := range m.Seen {
		out = append(out, s)
	}
	return out
}

// clone is a deep copy, so a run can change it without touching the lake's current one.
func (m Manifest) clone() Manifest {
	c := m
	c.RunIDs = nil
	c.Tables = make(map[string][]File, len(m.Tables))
	for k, v := range m.Tables {
		c.Tables[k] = append([]File(nil), v...)
	}
	c.Seen = make(map[string]string, len(m.Seen))
	for k, v := range m.Seen {
		c.Seen[k] = v
	}
	c.Repos = make(map[string]RepoState, len(m.Repos))
	for k, v := range m.Repos {
		v.CompleteTips = append([]string(nil), v.CompleteTips...)
		c.Repos[k] = v
	}
	c.Functions = maps.Clone(m.Functions)
	return c
}

// sum is the checksum of the document with its Checksum field empty.
func (m Manifest) sum() (string, error) {
	m.Checksum = ""
	b, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	return digest.Tagged(digest.Full, b), nil
}

// encode fills the checksum and returns the indented document.
func (m Manifest) encode() ([]byte, error) {
	sum, err := m.sum()
	if err != nil {
		return nil, err
	}
	m.Checksum = sum
	b, err := json.MarshalIndent(m, "", "  ")
	return append(b, '\n'), err
}

// decodeManifest reads a manifest and checks its checksum, format and lake id.
func decodeManifest(r io.Reader, lakeID string) (Manifest, error) {
	var m Manifest
	dec := json.NewDecoder(io.LimitReader(r, 256<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return m, err
	}
	sum, err := m.sum()
	if err != nil {
		return m, err
	}
	switch {
	case m.Checksum != sum:
		return m, errors.New("checksum does not match")
	case m.Format != Format:
		return m, fmt.Errorf("format %d is not %d", m.Format, Format)
	case lakeID != "" && m.LakeID != lakeID:
		return m, fmt.Errorf("lake id %q is not this lake's %q", m.LakeID, lakeID)
	}
	// A manifest is integrity-checked by its own checksum, not signed: a hostile lake can
	// recompute the checksum. Every file name it lists is later read by the query engine
	// (absPaths joins it onto the lake dir, read_parquet opens it outside the os.Root the
	// manifest file itself is read through), so a name must stay inside the lake. Reject any
	// path that is absolute or climbs out with ".." (atlas/rfc/0004, Security).
	for _, name := range m.names() {
		if !filepath.IsLocal(filepath.FromSlash(name)) {
			return m, fmt.Errorf("manifest names a non-local path %q", name)
		}
	}
	return m, nil
}

// manifestName is the file name of manifest seq, inside manifest/.
func manifestName(seq int64) string { return lakedir.ManifestName(seq) }

// parseManifestName returns the sequence number of a manifest file name.
func parseManifestName(name string) (int64, bool) {
	if !strings.HasPrefix(name, "m-") || path.Ext(name) != ".json" {
		return 0, false
	}
	seq, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(name, "m-"), ".json"), 10, 64)
	return seq, err == nil && seq > 0
}

// readManifest opens manifest/<name> in root.
func readManifest(root *os.Root, name, lakeID string) (Manifest, error) {
	f, err := root.Open(path.Join(manifestDir, name))
	if err != nil {
		return Manifest{}, err
	}
	defer func() { _ = f.Close() }()
	m, err := decodeManifest(f, lakeID)
	if err != nil {
		return m, fmt.Errorf("lake: manifest %s: %w", name, err)
	}
	return m, nil
}

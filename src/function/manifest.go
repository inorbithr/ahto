package function

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/0x19/ahto/src/function/guest"
	functionv1 "github.com/0x19/ahto/src/pb/ahto/function/v1"
)

// ManifestFile is the name of a function's manifest in its directory.
const ManifestFile = "function.yaml"

// The defaults of a manifest's limits.
const (
	DefaultMemory    = 64 << 20
	DefaultDeadline  = 5 * time.Second
	DefaultBatchRows = 4096
	// MaxMemory is the most memory a function may ask for: 4 GiB, all a 32-bit module can
	// address.
	MaxMemory = 4 << 30
)

// The grants a manifest may name.
const (
	GrantBlobs = "blobs" // may call read_blob
	GrantSQL   = "sql"   // may call query
)

// Manifest is a function's function.yaml (atlas/rfc/0007, Contract sketch).
type Manifest struct {
	// Name is the function's name: lower case letters, digits and underscores.
	Name string `yaml:"name"`
	// Module is the .wasm file, relative to the manifest's directory.
	Module string `yaml:"module"`
	// Trigger is on_commit, on_blob, on_snapshot, on_view or on_call.
	Trigger string `yaml:"trigger"`
	Input   Input  `yaml:"input"`
	Output  Output `yaml:"output"`
	// Grants are what the function may call besides log: blobs, sql.
	Grants []string `yaml:"grants"`
	Limits Limits   `yaml:"limits"`
}

// Input is what a function reads.
type Input struct {
	Match Match `yaml:"match"`
	// Columns are the input columns the function gets, e.g. blob_oid, path, language.
	Columns []string `yaml:"columns"`
}

// Match picks the rows of an on_blob function. The derive stage applies it; Run does not.
type Match struct {
	Language []string `yaml:"language"`
	Paths    []string `yaml:"paths"`
	// MaxBytes is the largest blob the function gets, and the largest read_blob returns.
	MaxBytes Bytes `yaml:"max_bytes"`
}

// Output is what a function writes.
type Output struct {
	// Table is the derived table, fn_ and the name by default.
	Table string `yaml:"table"`
	// Columns are the output columns in order, each with its type.
	Columns []OutputColumn `yaml:"-"`
}

// OutputColumn is one output column.
type OutputColumn struct {
	Name string
	Type guest.ColumnType
}

// UnmarshalYAML reads output, keeping the order of the columns mapping.
func (o *Output) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return errors.New("output: want a mapping")
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		k, v := node.Content[i], node.Content[i+1]
		switch k.Value {
		case "table":
			o.Table = v.Value
		case "columns":
			if v.Kind != yaml.MappingNode {
				return errors.New("output.columns: want a mapping of name to type")
			}
			for j := 0; j+1 < len(v.Content); j += 2 {
				name, typ := v.Content[j].Value, v.Content[j+1].Value
				t, ok := columnTypes[typ]
				if !ok {
					return fmt.Errorf("output.columns.%s: unknown type %q (want varchar, int32, int64, float64, boolean or blob)", name, typ)
				}
				o.Columns = append(o.Columns, OutputColumn{Name: name, Type: t})
			}
		default:
			return fmt.Errorf("output: unknown field %q", k.Value)
		}
	}
	return nil
}

var columnTypes = map[string]guest.ColumnType{
	"varchar": guest.Varchar, "int32": guest.Int32, "int64": guest.Int64,
	"float64": guest.Float64, "boolean": guest.Boolean, "blob": guest.Blob,
}

// Limits bound one batch of a run.
type Limits struct {
	// Memory is the most linear memory the module may grow to, e.g. 64MiB.
	Memory Bytes `yaml:"memory"`
	// DeadlinePerBatch is how long one batch may run, e.g. 5s.
	DeadlinePerBatch time.Duration `yaml:"deadline_per_batch"`
	// BatchRows is the most input rows per batch.
	BatchRows int `yaml:"batch_rows"`
}

// Bytes is a size that reads 1048576, 64KiB, 64MiB or 1GiB.
type Bytes int64

// UnmarshalYAML reads a size.
func (b *Bytes) UnmarshalYAML(node *yaml.Node) error {
	n, err := ParseBytes(node.Value)
	if err != nil {
		return err
	}
	*b = Bytes(n)
	return nil
}

// ParseBytes reads a size: a number of bytes with an optional KiB, MiB or GiB suffix.
func ParseBytes(s string) (int64, error) {
	s = strings.TrimSpace(s)
	mul := int64(1)
	for suffix, m := range map[string]int64{"KiB": 1 << 10, "MiB": 1 << 20, "GiB": 1 << 30} {
		if strings.HasSuffix(s, suffix) {
			s, mul = strings.TrimSpace(strings.TrimSuffix(s, suffix)), m
			break
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 || n > (1<<62)/mul {
		return 0, fmt.Errorf("size %q: want bytes, or a number with KiB, MiB or GiB", s)
	}
	return n * mul, nil
}

var (
	nameRE  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
	tableRE = regexp.MustCompile(`^fn_[a-z0-9_]{1,60}$`)

	triggers = map[string]functionv1.Trigger{
		"on_commit":   functionv1.Trigger_TRIGGER_COMMIT,
		"on_blob":     functionv1.Trigger_TRIGGER_BLOB,
		"on_snapshot": functionv1.Trigger_TRIGGER_SNAPSHOT,
		"on_view":     functionv1.Trigger_TRIGGER_VIEW,
		"on_call":     functionv1.Trigger_TRIGGER_CALL,
	}
)

// ParseManifest reads and checks a function.yaml, and fills in the defaults.
func ParseManifest(data []byte) (*Manifest, error) {
	m := &Manifest{}
	if err := yaml.Load(data, m, yaml.WithKnownFields()); err != nil {
		return nil, fmt.Errorf("%s: %w", ManifestFile, err)
	}
	if err := m.check(); err != nil {
		return nil, fmt.Errorf("%s: %w", ManifestFile, err)
	}
	return m, nil
}

// TriggerOf is the proto trigger of the manifest's trigger.
func (m *Manifest) TriggerOf() functionv1.Trigger { return triggers[m.Trigger] }

// IDColumn is the column that keys a row of a row-keyed trigger: blob_oid for on_blob,
// commit_oid for on_commit, else "" (the whole request is one input).
func (m *Manifest) IDColumn() string {
	switch m.Trigger {
	case "on_blob":
		return "blob_oid"
	case "on_commit":
		return "commit_oid"
	}
	return ""
}

// Granted says whether the manifest names the grant.
func (m *Manifest) Granted(grant string) bool {
	return slices.Contains(m.Grants, grant)
}

func (m *Manifest) check() error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if !nameRE.MatchString(m.Name) {
		bad("name %q: want lower case letters, digits and _, starting with a letter", m.Name)
	}
	if m.Module == "" || path.Ext(m.Module) != ".wasm" || !localPath(m.Module) {
		bad("module %q: want a .wasm file in the manifest's directory", m.Module)
	}
	if _, ok := triggers[m.Trigger]; !ok {
		bad("trigger %q: want on_commit, on_blob, on_snapshot, on_view or on_call", m.Trigger)
	}
	if m.Input.Match.MaxBytes < 0 {
		bad("input.match.max_bytes: negative")
	}
	for _, p := range m.Input.Match.Paths {
		if _, err := path.Match(p, ""); err != nil {
			bad("input.match.paths %q: %v", p, err)
		}
	}
	if (len(m.Input.Match.Language) > 0 || len(m.Input.Match.Paths) > 0 || m.Input.Match.MaxBytes > 0) && m.Trigger != "on_blob" {
		bad("input.match: only an on_blob function matches blobs")
	}
	if dup := duplicate(m.Input.Columns); dup != "" {
		bad("input.columns: %s twice", dup)
	}
	if m.Output.Table == "" && nameRE.MatchString(m.Name) {
		m.Output.Table = "fn_" + m.Name
	}
	if !tableRE.MatchString(m.Output.Table) {
		bad("output.table %q: want fn_ and lower case letters, digits and _", m.Output.Table)
	}
	if len(m.Output.Columns) == 0 {
		bad("output.columns: none")
	}
	names := make([]string, len(m.Output.Columns))
	for i, c := range m.Output.Columns {
		names[i] = c.Name
		if !nameRE.MatchString(c.Name) {
			bad("output.columns %q: want lower case letters, digits and _", c.Name)
		}
	}
	if dup := duplicate(names); dup != "" {
		bad("output.columns: %s twice", dup)
	}
	if id := m.IDColumn(); id != "" {
		if !slices.Contains(m.Input.Columns, id) {
			bad("input.columns: an %s function needs %s", m.Trigger, id)
		}
		if i := m.outputIndex(id); i < 0 || m.Output.Columns[i].Type != guest.Varchar {
			bad("output.columns: an %s function writes %s: varchar, so each row maps to its input", m.Trigger, id)
		}
	}
	for _, g := range m.Grants {
		if g != GrantBlobs && g != GrantSQL {
			bad("grants %q: want blobs or sql", g)
		}
	}
	if dup := duplicate(m.Grants); dup != "" {
		bad("grants: %s twice", dup)
	}
	l := &m.Limits
	if l.Memory == 0 {
		l.Memory = DefaultMemory
	}
	if l.Memory < 64<<10 || l.Memory > MaxMemory {
		bad("limits.memory %d: want 64KiB to 4GiB", l.Memory)
	}
	if l.DeadlinePerBatch == 0 {
		l.DeadlinePerBatch = DefaultDeadline
	}
	if l.DeadlinePerBatch < 0 || l.DeadlinePerBatch > 10*time.Minute {
		bad("limits.deadline_per_batch %s: want up to 10m", l.DeadlinePerBatch)
	}
	if l.BatchRows == 0 {
		l.BatchRows = DefaultBatchRows
	}
	if l.BatchRows < 0 || l.BatchRows > 1<<20 {
		bad("limits.batch_rows %d: want 1 to 1048576", l.BatchRows)
	}
	return errors.Join(errs...)
}

func (m *Manifest) outputIndex(name string) int {
	return slices.IndexFunc(m.Output.Columns, func(c OutputColumn) bool { return c.Name == name })
}

// pages is the memory limit in 64 KiB WebAssembly pages.
func (m *Manifest) pages() uint32 { return uint32(m.Limits.Memory >> 16) } //nolint:gosec // at most 65536

// localPath says whether p names a file inside its directory.
func localPath(p string) bool {
	return p == path.Clean(p) && !path.IsAbs(p) && p != ".." && !strings.HasPrefix(p, "../") && !strings.Contains(p, "\\")
}

func duplicate(s []string) string {
	seen := map[string]bool{}
	for _, v := range s {
		if seen[v] {
			return v
		}
		seen[v] = true
	}
	return ""
}

// Version is a module's version: "sha256:" and the hex SHA-256 of its bytes.
func Version(module []byte) string {
	sum := sha256.Sum256(module)
	return "sha256:" + hex.EncodeToString(sum[:])
}

package function

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	"github.com/inorbithr/ahto/src/function/guest"
	"github.com/inorbithr/ahto/src/internal/digest"
	"github.com/inorbithr/ahto/src/internal/repoglob"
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

	// What the function says of itself, as a built-in does (Builtin): a title (the name
	// when empty), what it answers, a category (Categories), tags, and the params a Call
	// takes. One check serves both kinds (checkMeta, checkArgs).
	Title       string   `yaml:"title"`
	Description string   `yaml:"description"`
	Category    string   `yaml:"category"`
	Tags        []string `yaml:"tags"`
	Params      []Param  `yaml:"params"`
}

// Input is what a function reads.
type Input struct {
	Match Match `yaml:"match"`
	// Columns are the input columns the function gets, e.g. blob_oid, path, language:
	// a list of names, each varchar, or a mapping of name to type like output.columns.
	Columns Columns `yaml:"columns"`
}

// Match picks the rows of an on_blob function. Matches is the rule; Run does not apply
// it, the derive stage will.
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
	Columns Columns `yaml:"-"`
}

// Column is one named, typed input or output column.
type Column struct {
	Name string
	Type guest.ColumnType
	// Description says what the column holds, as Col.Description does for a built-in;
	// it shows in the schema. Empty for the short form (name: type).
	Description string
}

// Columns are columns in order.
type Columns []Column

// Names returns the column names in order.
func (cs Columns) Names() []string {
	names := make([]string, len(cs))
	for i, c := range cs {
		names[i] = c.Name
	}
	return names
}

// Index returns the position of the column named name, or -1.
func (cs Columns) Index(name string) int {
	return slices.IndexFunc(cs, func(c Column) bool { return c.Name == name })
}

// UnmarshalYAML reads input.columns: a list of names, each varchar, or a mapping of
// name to type.
func (cs *Columns) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.SequenceNode {
		for _, n := range node.Content {
			*cs = append(*cs, Column{Name: n.Value, Type: guest.Varchar})
		}
		return nil
	}
	return cs.read(node, "input.columns")
}

// read reads a mapping of name to type, keeping its order. A value is the type alone
// (name: varchar) or a mapping with the type and a description
// (name: {type: varchar, description: what it holds}).
func (cs *Columns) read(node *yaml.Node, field string) error {
	if node.Kind != yaml.MappingNode {
		return errors.New(field + ": want a mapping of name to type")
	}
	for j := 0; j+1 < len(node.Content); j += 2 {
		name, v := node.Content[j].Value, node.Content[j+1]
		typ, desc := v.Value, ""
		if v.Kind == yaml.MappingNode {
			typ = ""
			for k := 0; k+1 < len(v.Content); k += 2 {
				switch key, val := v.Content[k].Value, v.Content[k+1].Value; key {
				case "type":
					typ = val
				case "description":
					desc = val
				default:
					return fmt.Errorf("%s.%s: unknown field %q (want type and description)", field, name, key)
				}
			}
		}
		t, ok := columnTypes[typ]
		if !ok {
			return fmt.Errorf("%s.%s: unknown type %q (want varchar, int32, int64, uint64, float64, boolean or blob)", field, name, typ)
		}
		*cs = append(*cs, Column{Name: name, Type: t, Description: desc})
	}
	return nil
}

// Matches says whether the blob at repository path p, in language lang and of size
// bytes, is one an on_blob function gets. An empty list or a zero max_bytes matches all.
// A pattern with a slash is path.Match against the whole path from the repository root;
// one without a slash matches the base name at any depth, as in .gitignore. There is
// no **. Languages compare without case.
func (m Match) Matches(p, lang string, size int64) bool {
	if m.MaxBytes > 0 && size > int64(m.MaxBytes) {
		return false
	}
	if len(m.Language) > 0 && !slices.ContainsFunc(m.Language, func(l string) bool { return strings.EqualFold(l, lang) }) {
		return false
	}
	return len(m.Paths) == 0 || slices.ContainsFunc(m.Paths, func(pat string) bool {
		name := p
		if !strings.Contains(pat, "/") {
			name = path.Base(p)
		}
		return repoglob.Match(pat, name)
	})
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
			if err := o.Columns.read(v, "output.columns"); err != nil {
				return err
			}
		default:
			return fmt.Errorf("output: unknown field %q", k.Value)
		}
	}
	return nil
}

// typeName is the manifest name of a column type.
func typeName(t functionv1.ColumnType) string {
	for name, ct := range columnTypes {
		if functionv1.ColumnType(ct) == t {
			return name
		}
	}
	return "untyped"
}

// columnTypes are the column types by their manifest name, guest.ColumnType.String.
var columnTypes = func() map[string]guest.ColumnType {
	m := map[string]guest.ColumnType{}
	for t := guest.Varchar; t <= guest.Uint64; t++ {
		m[t.String()] = t
	}
	return m
}()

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
	err := yaml.Load(data, m, yaml.WithKnownFields())
	var load *yaml.LoadErrors
	if err != nil && !errors.As(err, &load) {
		return nil, fmt.Errorf("%s: %w", ManifestFile, err) // not YAML: nothing to check
	}
	// A field of the wrong type or an unknown field still loads the rest, so the check
	// runs too and an add answers every error at once.
	if err = errors.Join(err, m.check()); err != nil {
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
		if err := repoglob.Syntax(p); err != nil {
			bad("input.match.paths %q: %v", p, err)
		}
	}
	if (len(m.Input.Match.Language) > 0 || len(m.Input.Match.Paths) > 0 || m.Input.Match.MaxBytes > 0) && m.Trigger != "on_blob" {
		bad("input.match: only an on_blob function matches blobs")
	}
	if dup := duplicate(m.Input.Columns.Names()); dup != "" {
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
	names := m.Output.Columns.Names()
	for _, c := range m.Output.Columns {
		if !nameRE.MatchString(c.Name) {
			bad("output.columns %q: want lower case letters, digits and _", c.Name)
		}
	}
	if dup := duplicate(names); dup != "" {
		bad("output.columns: %s twice", dup)
	}
	if id := m.IDColumn(); id != "" {
		if i := m.Input.Columns.Index(id); i < 0 {
			bad("input.columns: an %s function needs %s", m.Trigger, id)
		} else if m.Input.Columns[i].Type != guest.Varchar {
			bad("input.columns: an %s function reads %s: varchar", m.Trigger, id)
		}
		if i := m.Output.Columns.Index(id); i < 0 || m.Output.Columns[i].Type != guest.Varchar {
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
	errs = append(errs, checkMeta(m.Category, m.Tags, m.Params)...)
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
	return digest.Tagged(digest.Full, module)
}

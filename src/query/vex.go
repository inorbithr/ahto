package query

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/inorbithr/ahto/src/deps"
)

// VEXPattern matches the path of the file a repository records its justified
// determinations in (atlas/rfc/0009): committed in the repository that is graded, so the
// evidence is reviewed and versioned with the code.
const VEXPattern = `^\.ahto/security\.vex\.ya?ml$`

// The status of a record: the advisory does not apply (not_affected, with one of the
// justification codes), or the maintainer knowingly lives with it (accepted).
const (
	VEXNotAffected = "not_affected"
	VEXAccepted    = "accepted"
)

// VEXJustifications are the CISA VEX justification codes a not_affected record names.
var VEXJustifications = []string{
	"component_not_present",
	"vulnerable_code_not_present",
	"vulnerable_code_not_in_execute_path",
	"vulnerable_code_cannot_be_controlled_by_adversary",
	"inline_mitigations_already_exist",
}

// VEXRecord is one determination of the file, as written.
type VEXRecord struct {
	Advisory      string `yaml:"advisory" json:"advisory"` // a GHSA or CVE id, matched against a finding's ids and aliases
	Status        string `yaml:"status" json:"status"`
	Justification string `yaml:"justification" json:"justification"`
	Evidence      string `yaml:"evidence" json:"evidence"`
	Author        string `yaml:"author" json:"author"`
	Date          string `yaml:"date" json:"date"`                           // YYYY-MM-DD
	Package       string `yaml:"package,omitempty" json:"package,omitempty"` // narrows the record to one package
	Line          int    `yaml:"-" json:"line"`                              // the line of the record in the file
}

// VEXFile is a parsed file: its records, valid.
type VEXFile struct {
	Source  string
	Records []VEXRecord
}

// VEXStatus is the record that matched a finding, as the finding carries it. A finding
// with one is listed, never hidden, and is not graded unless Lapsed.
type VEXStatus struct {
	Status        string `json:"status"`
	Justification string `json:"justification"`
	Evidence      string `json:"evidence"`
	Author        string `json:"author"`
	Date          string `json:"date"`
	Source        string `json:"source"` // the file and line of the record
	// Lapsed is set on an accepted record once a fix is known: the finding is graded
	// again, since the reason to live with it is gone. A not_affected record does not
	// lapse: a fix existing does not make the vulnerable code reachable.
	Lapsed bool `json:"lapsed,omitempty"`
}

// VEXReport is what reading the file said, for the posture.
type VEXReport struct {
	Source   string   `json:"source,omitempty"`   // the file read; empty when the repository has none
	Error    string   `json:"error,omitempty"`    // why it was refused: no record of it applies
	Warnings []string `json:"warnings,omitempty"` // records that match no finding at this commit
}

// The most a VEX file may be: a determination file is read by hand, so a blob over a
// mebibyte or a list over ten thousand records is refused rather than parsed. No shared
// limit exists for the other repository files (manifests are bounded by count, not size).
const (
	MaxVEXBytes   = 1 << 20
	MaxVEXRecords = 10_000
)

var vexKeys = []string{"advisory", "status", "justification", "evidence", "author", "date", "package"}

// ParseVEX reads the file at source. It refuses the whole file when a record is invalid,
// naming each fault by file and line: a half-read file would grade a repository on
// records its author did not mean to apply.
func ParseVEX(source string, data []byte) (*VEXFile, error) {
	if len(data) > MaxVEXBytes {
		return nil, fmt.Errorf("%s: %d bytes is over the %d byte limit of a VEX file", source, len(data), MaxVEXBytes)
	}
	var root yaml.Node
	if err := deps.ReadYAML(data, &root); err != nil {
		return nil, fmt.Errorf("%s: %w", source, err)
	}
	f := &VEXFile{Source: source}
	if root.Kind == 0 {
		return f, nil // an empty file
	}
	top := &root
	if top.Kind == yaml.DocumentNode && len(top.Content) > 0 {
		top = top.Content[0]
	}
	if top.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s:%d: want a mapping with a records list", source, top.Line)
	}
	var list *yaml.Node
	var errs []error
	for i := 0; i+1 < len(top.Content); i += 2 {
		if top.Content[i].Value == "records" {
			list = top.Content[i+1]
		} else {
			errs = append(errs, fmt.Errorf("%s:%d: unknown key %q (want records)", source, top.Content[i].Line, top.Content[i].Value))
		}
	}
	if list != nil && list.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("%s:%d: records must be a list", source, list.Line)
	}
	if list != nil && len(list.Content) > MaxVEXRecords {
		return nil, fmt.Errorf("%s:%d: %d records is over the limit of %d in a VEX file", source, list.Line, len(list.Content), MaxVEXRecords)
	}
	if list != nil {
		for _, n := range list.Content {
			r, err := parseVEXRecord(source, n)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			f.Records = append(f.Records, r)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return f, nil
}

func parseVEXRecord(source string, n *yaml.Node) (VEXRecord, error) {
	r := VEXRecord{Line: n.Line}
	bad := func(format string, a ...any) (VEXRecord, error) {
		return r, fmt.Errorf("%s:%d: %s", source, n.Line, fmt.Sprintf(format, a...))
	}
	if n.Kind != yaml.MappingNode {
		return bad("a record must be a mapping")
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if k := n.Content[i]; !slices.Contains(vexKeys, k.Value) {
			return r, fmt.Errorf("%s:%d: unknown field %q", source, k.Line, k.Value)
		}
	}
	if err := n.Decode(&r); err != nil {
		return bad("%v", err)
	}
	r.Line = n.Line
	for _, f := range [][2]string{{"advisory", r.Advisory}, {"justification", r.Justification}, {"evidence", r.Evidence},
		{"author", r.Author}, {"date", r.Date}} {
		if strings.TrimSpace(f[1]) == "" {
			return bad("%s is required", f[0])
		}
	}
	if strings.ContainsAny(r.Advisory, " \t") {
		return bad("advisory %q is not an id", r.Advisory)
	}
	switch r.Status {
	case VEXNotAffected:
		if !slices.Contains(VEXJustifications, r.Justification) {
			return bad("justification %q is not a VEX code (%s)", r.Justification, strings.Join(VEXJustifications, ", "))
		}
	case VEXAccepted:
	default:
		return bad("status %q must be %s or %s", r.Status, VEXNotAffected, VEXAccepted)
	}
	if _, err := time.Parse(time.DateOnly, r.Date); err != nil {
		return bad("date %q must be YYYY-MM-DD", r.Date)
	}
	return r, nil
}

// matches says whether the record is about finding f: its advisory is one of the
// finding's ids, its CVE, its aliases or the ids it was folded with, in the package the
// record names when it names one.
func (r *VEXRecord) matches(f *Finding) bool {
	if r.Package != "" && !strings.EqualFold(r.Package, f.Package) {
		return false
	}
	ids := append([]string{f.ID, f.CVE}, append(slices.Clone(f.Aliases), f.Also...)...)
	return slices.ContainsFunc(ids, func(id string) bool { return id != "" && strings.EqualFold(id, r.Advisory) })
}

// Apply marks the findings the records are about, the first record that matches each,
// and returns a warning for each record that matches none. A code finding has no
// advisory id and is never matched. A finding is never removed.
func (v *VEXFile) Apply(findings []Finding) (warnings []string) {
	used := make([]bool, len(v.Records))
	for i := range findings {
		f := &findings[i]
		if f.Kind != KindDependency && f.Kind != KindCommit {
			continue
		}
		for j := range v.Records {
			r := &v.Records[j]
			if !r.matches(f) {
				continue
			}
			used[j] = true
			if f.VEX == nil {
				f.VEX = &VEXStatus{Status: r.Status, Justification: r.Justification, Evidence: r.Evidence, Author: r.Author,
					Date: r.Date, Source: fmt.Sprintf("%s:%d", v.Source, r.Line), Lapsed: r.Status == VEXAccepted && f.Fixable()}
			}
		}
	}
	for j, r := range v.Records {
		if !used[j] {
			warnings = append(warnings, fmt.Sprintf("%s:%d: %s matches no finding at this commit", v.Source, r.Line, r.Advisory))
		}
	}
	return warnings
}

// Graded says whether the finding counts toward the grade: a dangerous call is listed but
// not graded, nor one set aside (in tests or examples), nor one in a
// development-only package (Development, counted apart), and neither is a finding a valid record says is not affected or accepted.
func (f *Finding) Graded() bool {
	return IsGradedKind(f.Kind) && f.Aside == "" && !f.Development && (f.VEX == nil || f.VEX.Lapsed)
}

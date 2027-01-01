package deps

import (
	"bytes"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
	"go.yaml.in/yaml/v4"
)

// MaxBytes is how large the file at p may be to be read: a lock file, a project file beside one, a file of pins or of
// the policy for updates. The largest seen in 20 large public repositories (2026-12-30) are a uv.lock of 3.5 MB, a
// pnpm-lock.yaml of 1.7 MB, a pyproject.toml of 88 KB and a go.mod of 47 KB. At these limits one file of the
// densest forms we know takes up to about 550 MB to read, most of them under 450; it differs from run to run.
func MaxBytes(p string) int64 {
	switch base := path.Base(p); {
	case base == "pnpm-lock.yaml":
		return 4 << 20
	case slices.Contains([]string{".toml", ".yaml", ".yml", ".mod"}, path.Ext(base)), base == "Pipfile":
		return 1 << 20
	}
	return 8 << 20
}

// Unread is what a Sibling answers for a file that is there and was not read: no reader takes it, so it is not mistaken
// for a project without that file.
var Unread = []byte{0}

const (
	// maxKeySteps bounds the keys a file may have. The readers of TOML and YAML compare each key with the ones before it,
	// so a file with twice the keys takes four times as long. This many steps take up to about a second; one table may have
	// about 22,000 keys.
	maxKeySteps = 250_000_000
	maxKeyParts = 1000
	// maxKept is how many keys and entries of lists the TOML reader may hold at one time.
	maxKept = 200_000
	// clearSteps and nameSteps are what the next element of an array table costs beside a comparison: the TOML reader goes
	// over all it holds several times to drop the element before, and over the name of every array table it has met.
	clearSteps, nameSteps = 8, 4
	// nodeSteps is what a visit of a node in YAML costs: about 3.9 million of them are the most, more than a file of 4 MB
	// has.
	nodeSteps = 64
	// refSteps is what a visit costs behind a reference, the nodes inside included, so that 50,000 are the most: the reader
	// does all its work for a node again at each visit, and keeps an error for each value it cannot take. The 48 files of
	// these kinds in six large public repositories (2026-12-30) have no reference at all.
	refSteps = maxKeySteps / 50_000
	// A name costs by its length too: longBytes of it are compared in about the time of a step.
	longBytes = 64
	// The YAML reader goes over a text at each visit, which costs a step for each byte. It tries what begins like a number
	// as several kinds of them, and decodes a binary text into a new one: numberSteps for each byte.
	numberSteps = 8
	// maxMarks bounds the values that a YAML file may hold, by the bytes that can begin or end one: its reader makes a node
	// for each value before any is counted, up to two nodes for a mark. At the density of the real pnpm-lock.yaml files we
	// looked at (2026-12-30), one of 4 MB has under 300,000.
	maxMarks = 750_000
	// maxTOMLMarks is the same for a file in TOML, where the parts of a key are values too: the reader holds all of one
	// expression at once, up to three nodes for two marks. Of the real lock files we looked at, the densest would have
	// under 1,000,000 at 8 MB.
	maxTOMLMarks = 1_500_000
	// maxErrors is how many wrong values of a YAML file its error names.
	maxErrors = 5
	// maxYAMLDepth is the YAML reader's own limit. A reference to what is around it goes over it here.
	maxYAMLDepth = 10000
)

var (
	errKeys      = errors.New("too many keys to compare")
	errDepth     = fmt.Errorf("nested over %d levels deep", maxYAMLDepth)
	errMarks     = fmt.Errorf("over %d values and separators", maxMarks)
	errTOMLMarks = fmt.Errorf("over %d values and separators", maxTOMLMarks)
	errTags      = errors.New("a %TAG directive is not read here")
)

// ReadTOML is toml.Unmarshal for a file of a repository: it refuses one with too many keys, or with a key of more than
// maxKeyParts parts, before it is decoded.
func ReadTOML(data []byte, v any) error {
	marks := 0
	for _, c := range data { // before checkTOML, whose parser is through a whole expression before it gives it back
		switch c {
		case ',', '=', '[', '{', '.', '\n':
			marks++
		}
	}
	if marks > maxTOMLMarks {
		return errTOMLMarks
	}
	if _, _, err := checkTOML(data); err != nil {
		return err
	}
	return toml.Unmarshal(data, v)
}

// checkTOML goes over the expressions of a TOML file and adds up how many keys the reader has kept, at each new one. It
// drops those of an array table when the next element starts. It answers with the steps, and the most keys and entries held.
// It follows what go-toml 2.4.3 does, as checkYAML does for yaml 4.0.0: see TestCountedReaders before a new version.
func checkTOML(data []byte) (steps, most int, err error) {
	var p unstable.Parser
	p.Reset(data)
	kept := map[string]*int{} // by the first part of the key
	of := func(first []byte) *int {
		n, ok := kept[string(first)]
		if !ok {
			n = new(int)
			kept[string(first)] = n
		}
		return n
	}
	all := 0
	arrays := map[string]struct{}{} // the names of the array tables, which the reader never drops
	var name []byte
	var table *int // of the table the keys are in, looked up once: its name may be as long as the file
	// from is how many entries stand before the inline table the key is in, where the reader begins to look.
	add := func(held *int, from int, it unstable.Iterator) error {
		parts, long := 0, 0
		for it.Next() {
			parts++
			long += len(it.Node().Data) / longBytes
		}
		if parts > maxKeyParts {
			return fmt.Errorf("a key of over %d parts", maxKeyParts)
		}
		all += parts
		*held += parts
		most = max(most, all)
		if steps += (all - from) * (parts + long); steps > maxKeySteps || all > maxKept {
			return errKeys
		}
		return nil
	}
	var values func(held *int, from int, n *unstable.Node) error
	values = func(held *int, from int, n *unstable.Node) error { // the keys of the inline tables in a value
		if n.Kind != unstable.Array && n.Kind != unstable.InlineTable {
			return nil
		}
		for it := n.Children(); it.Next(); {
			c := it.Node()
			switch c.Kind {
			case unstable.KeyValue:
				if err := add(held, from, c.Key()); err != nil {
					return err
				}
				c = c.Value()
			case unstable.Array, unstable.InlineTable:
				all++ // the reader keeps an entry without a name for it
				*held++
			default:
			}
			if err := values(held, all, c); err != nil {
				return err
			}
		}
		return nil
	}
	for p.NextExpression() {
		e := p.Expression()
		if e.Kind != unstable.KeyValue && e.Kind != unstable.Table && e.Kind != unstable.ArrayTable {
			continue
		}
		it := e.Key()
		it.Next()
		held := table
		if e.Kind != unstable.KeyValue || table == nil {
			held = of(it.Node().Data)
		}
		if e.Kind != unstable.KeyValue {
			table = held
			if e.Kind == unstable.ArrayTable {
				name = name[:0]
				for k := e.Key(); k.Next(); {
					name = append(append(name, k.Node().Data...), 0)
				}
				steps += clearSteps*all + (nameSteps+len(name)/longBytes)*len(arrays)
				if _, ok := arrays[string(name)]; !ok {
					arrays[string(name)] = struct{}{}
				}
				if it.IsLast() {
					all -= *held
					*held = 0
				}
			}
		}
		if err := add(held, 0, e.Key()); err != nil {
			return steps, most, err
		}
		if e.Kind == unstable.KeyValue {
			if err := values(held, all, e.Value()); err != nil {
				return steps, most, err
			}
			if most = max(most, all); all > maxKept {
				return steps, most, errKeys
			}
		}
	}
	return steps, most, p.Error()
}

// plainYAML refuses what checkYAML would see too late, because the reader is through the file before it: too many values,
// and a directive for tags, whose text each node gets for itself. The directive stands at the start of a line, whose end
// before it may be any of the five that YAML has, or a byte order mark. In UTF-16 the word is enough.
func plainYAML(data []byte) error {
	marks := 0
	for i, c := range data {
		switch c {
		case ',', ':', '?', '[', '{', '\n', '\r':
			marks++
		case '-':
			if i+1 < len(data) && strings.IndexByte(" \t\r\n\x00", data[i+1]) >= 0 {
				marks++
			}
		case 0x85: // the last byte of the other three ends of a line that YAML has
			if i > 0 && data[i-1] == 0xC2 {
				marks++
			}
		case 0xA8, 0xA9:
			if i > 1 && data[i-1] == 0x80 && data[i-2] == 0xE2 {
				marks++
			}
		}
	}
	if marks > maxMarks {
		return errMarks
	}
	directive, wide := []byte("%TAG"), []byte("%\x00T\x00A\x00G")
	if bytes.HasPrefix(data, directive) || bytes.Contains(data, wide) {
		return errTags
	}
	for rest := data; ; {
		i := bytes.Index(rest, directive)
		if i < 0 {
			return nil
		}
		if i > 0 && strings.IndexByte("\n\r\x85\xa8\xa9\xbf", rest[i-1]) >= 0 { // the last bytes of them in UTF-8
			return errTags
		}
		rest = rest[i+1:]
	}
}

// ReadYAML is yaml.Unmarshal for a file of a repository: it refuses one with too many keys before it is decoded.
func ReadYAML(data []byte, v any) error {
	if err := plainYAML(data); err != nil {
		return err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil || doc.Kind == 0 { // 0: an empty file
		return err
	}
	return decodeYAML(&doc, new(int), v)
}

// decodeYAML is ReadYAML for one document of a file. steps goes on from one to the next.
func decodeYAML(doc *yaml.Node, steps *int, v any) error {
	if err := checkYAML(doc, steps, nodeSteps, 0, 0); err != nil {
		return err
	}
	err := doc.Decode(v)
	// It has an error for each value of a wrong kind, and its text joins them all: the first few say enough.
	if all := (*yaml.LoadErrors)(nil); errors.As(err, &all) && len(all.Errors) > maxErrors {
		return &yaml.LoadErrors{Errors: slices.Clone(all.Errors[:maxErrors])}
	}
	return err
}

// checkYAML is checkTOML for a document, whose reader compares the keys of one mapping with each other, each time that a
// reference leads to it. each is what a visit costs: nodeSteps, or refSteps behind a reference. merges is how many
// merges (<<) are around it: the reader makes all the keys inside again at each one.
func checkYAML(n *yaml.Node, steps *int, each, merges, depth int) error {
	if n.Kind == yaml.AliasNode { // its own text is the name of the reference
		*steps += len(n.Value)
		n, each = n.Alias, refSteps
	}
	text := len(n.Value) + len(n.Tag)
	if n.Kind == yaml.ScalarNode && n.Value != "" && (strings.IndexByte("+-.0123456789", n.Value[0]) >= 0 || strings.HasSuffix(n.Tag, "binary")) {
		text += len(n.Value) * (numberSteps - 1)
	}
	if each == refSteps || merges > 0 { // the whole tag stands in the error of each time
		text += len(n.Tag) * (numberSteps - 1)
	}
	*steps += each + merges*nodeSteps + (1+merges)*text
	if n.Kind == yaml.MappingNode {
		keys := len(n.Content) / 2
		*steps += keys * keys / 2
	}
	if *steps > maxKeySteps {
		return errKeys
	}
	if depth > maxYAMLDepth {
		return errDepth
	}
	if n.Kind == yaml.MappingNode {
		// The reader takes two keys for the same by these two, and names every such pair in its error.
		type key struct {
			kind  yaml.Kind
			value string
		}
		seen := make(map[key]int, len(n.Content)/2)
		var long map[int]int // how many long keys of each length: only those are compared to their end
		for i := 0; i < len(n.Content); i += 2 {
			k := n.Content[i]
			if line, ok := seen[key{k.Kind, k.Value}]; ok {
				return fmt.Errorf("line %d: a key that line %d has already", k.Line, line)
			}
			seen[key{k.Kind, k.Value}] = k.Line
			if size := len(k.Value); size >= longBytes {
				if long == nil {
					long = map[int]int{}
				}
				*steps += long[size] * (size / longBytes)
				long[size]++
			}
		}
	}
	for i, c := range n.Content {
		around := merges
		if n.Kind == yaml.MappingNode && i%2 == 1 && n.Content[i-1].ShortTag() == "!!merge" {
			around++
		}
		if err := checkYAML(c, steps, each, around, depth+1); err != nil {
			return err
		}
	}
	return nil
}

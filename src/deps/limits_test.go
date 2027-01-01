package deps

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"go.yaml.in/yaml/v4"
)

// numbered is unit n times, each % a number of its own.
func numbered(n int, unit string) string {
	var b strings.Builder
	for i := range n {
		b.WriteString(strings.ReplaceAll(unit, "%", strconv.Itoa(i)))
	}
	return b.String()
}

// A TOML or YAML file whose keys take too long to compare is refused before it is decoded, in every form that such keys
// have, and one with as many keys as a large project may have is read.
func TestKeyLimits(t *testing.T) {
	const many = 100000
	var names strings.Builder // 20,000 of them, 100 in each element
	for i := range 200 {
		names.WriteString("[[p]]\n" + strings.ReplaceAll(numbered(100, "[[p.a%]]\n"), "p.a", fmt.Sprintf("p.a%d_", i)))
	}
	for name, src := range map[string]string{
		"keys":                    numbered(many, "a% = 1\n"),
		"keys of a table":         "[t]\n" + numbered(many, "a% = 1\n"),
		"tables":                  numbered(many, "[a%]\n"),
		"array tables":            numbered(many, "[[a%]]\n"),
		"tables of an element":    "[[p]]\n" + numbered(many, "[p.a%]\n"),
		"one inline table":        "t = {" + numbered(many, "a% = 1, ") + "z = 1}\n",
		"inline tables in a list": "t = [" + numbered(many, "{a% = 1}, ") + "]\n",
		"dotted keys":             numbered(many/4, "a%.b.c.d = 1\n"),
		"beside an array table":   "[b]\n" + numbered(20000, "a% = 1\n") + strings.Repeat("[[p]]\n[p.q]\n", many),
		"after a list of lists":   "x = [" + strings.Repeat("[],", many) + "]\n" + numbered(5000, "a% = 1\n"),
		"names of array tables":   names.String() + strings.Repeat("[[p]]\n", 20000),
		"a list beside elements":  "[t]\nx = [" + strings.Repeat("[],", 150000) + "]\n" + strings.Repeat("[[p]]\n", 1000),
		"one long list of lists":  "[t]\nx = [" + strings.Repeat("[],", 300000) + "]\n",
		"a list under no name":    "[\"\".q]\np = [" + strings.Repeat("[],", 100000) + "]\n" + strings.Repeat("[[p]]\n", 1000),
		"a table without a name":  "[\"\"]\n" + numbered(20000, "a%.b = 1\n") + numbered(20000, "[[a%]]\n"),
		"one deep key":            strings.Repeat("a.", 1001) + "a = 1\n",
	} {
		t.Run(name, func(t *testing.T) {
			var v map[string]any
			t0 := time.Now()
			if err := ReadTOML([]byte(src), &v); err == nil || v != nil {
				t.Errorf("read in %s: %d tables, %v", time.Since(t0), len(v), err)
			}
		})
	}
	for name, src := range map[string]string{
		"keys of a table": "[t]\n" + numbered(10000, "a% = 1\n"),
		"packages":        numbered(50000, "[[package]]\nname = \"a%\"\nversion = \"1\"\nsource = {registry = \"x\"}\n"),
		"deep key":        strings.Repeat("a.", 998) + "a = 1\n",
		// The older form of poetry.lock has the files of every package in one table: 20,000 of them.
		"files of packages": "[metadata.files]\n" + numbered(500, "a% = [\n"+strings.Repeat("    {file = \"a.whl\", hash = \"sha256:00\"},\n", 40)+"]\n"),
	} {
		t.Run("read: "+name, func(t *testing.T) {
			var v map[string]any
			if err := ReadTOML([]byte(src), &v); err != nil || len(v) != 1 {
				t.Errorf("%d tables, %v", len(v), err)
			}
		})
	}
	// Each document of a file counts, not only the largest.
	docs := strings.Repeat("---\nx: {"+numbered(5000, "a%: 1, ")+"}\n", 50)
	if _, err := Parse("pnpm-lock.yaml", []byte(docs), nil); !errors.Is(err, errKeys) {
		t.Errorf("50 documents of 5,000 keys: %.300v", err)
	}
	lock := func(n int) []byte {
		return []byte("lockfileVersion: '9.0'\npackages:\n" + numbered(n, "  a%@1.0.0:\n    resolution: {integrity: x}\n"))
	}
	if ds, err := Parse("pnpm-lock.yaml", lock(15000), nil); err != nil || len(ds) != 15000 {
		t.Errorf("15,000 packages: %d, %v", len(ds), err)
	}
	for name, src := range map[string]string{
		"references":      "a: &a {" + numbered(3000, "k%: 1, ") + "}\nb: [" + strings.Repeat("*a, ", 1000) + "]\n",
		"of references":   "a: &a [x, x]\n" + numbered(1, "b: &b [*a, *a, *a, *a, *a, *a, *a, *a, *a, *a]\n") + "c: &c [" + strings.Repeat("*b, ", 5000) + "]\nd: [" + strings.Repeat("*c, ", 5000) + "]\n",
		"small mappings":  "a: &a {k: 1}\nb: &b [" + strings.Repeat("*a, ", 1000) + "]\nc: &c [" + strings.Repeat("*b, ", 1000) + "]\nd: [" + strings.Repeat("*c, ", 100) + "]\n",
		"round in itself": "a: &a [*a]\n",
	} {
		t0 := time.Now()
		var v map[string]any
		if err := ReadYAML([]byte(src), &v); err == nil {
			t.Errorf("%s: read in %s", name, time.Since(t0))
		}
	}
	// The same key twice is refused exactly where the YAML reader refuses it, at the first one.
	for _, src := range []string{"a: 1\na: 2\n", "a: 1\n\"a\": 2\n", "1: 1\n0x1: 2\n", "1: 1\n\"1\": 2\n", "a: {b: 1, b: 1}\n", "a: 1\nA: 2\n", "? [a]\n: 1\n? [b]\n: 2\n",
		"x: &x {a: 1}\ny: &y {b: 1}\nz:\n  <<: *x\n  <<: *y\n", "x: &x {a: 1}\nz:\n  <<: *x\n  a: 2\n", "~: 1\nnull: 2\n"} {
		var a, b yaml.Node
		if yaml.Unmarshal([]byte(src), &a) != nil {
			t.Fatalf("%q is no YAML", src)
		}
		var v any
		if lib, own := a.Decode(&v), ReadYAML([]byte(src), &b); (lib == nil) != (own == nil) {
			t.Errorf("%q: the reader says %v, the check %v", src, lib, own)
		}
	}
	for _, n := range []int{2, 1000} {
		if ds, err := Parse("pnpm-lock.yaml", []byte("lockfileVersion: '9.0'\npackages:\n"+strings.Repeat("  a:\n    b: 1\n", n)), nil); err == nil || len(ds) != 0 || len(err.Error()) > 200 {
			t.Errorf("one key %d times: %d, %.300v", n, len(ds), err)
		}
	}
	var some map[string]any
	if err := ReadYAML([]byte("a: &a {k: 1}\nb: [*a, *a]\n"), &some); err != nil || len(some) != 2 {
		t.Errorf("a few references: %v, %v", some, err)
	}
	if err := ReadYAML(nil, &some); err != nil {
		t.Errorf("an empty file: %v", err)
	}
	if ds, err := Parse("pnpm-lock.yaml", lock(30000), nil); err == nil || len(ds) != 0 {
		t.Errorf("30,000 packages: %d, %v", len(ds), err)
	}
}

// What a reference leads to is read again at each one, so the visits behind references have a limit. A file in which
// many entries share a block is read.
func TestReferences(t *testing.T) {
	shared := func(entries int) []byte { // a block of 40 nodes for each entry
		return []byte("x: &a [" + strings.Repeat("a, ", 39) + "]\nb: [" + strings.Repeat("*a, ", entries) + "]\n")
	}
	var some struct{ B [][]string }
	if err := ReadYAML(shared(300), &some); err != nil || len(some.B) != 300 || len(some.B[299]) != 39 {
		t.Errorf("300 entries with one block: %d read, %v", len(some.B), err)
	}
	if err := ReadYAML(shared(1200), &some); err != nil {
		t.Errorf("48,000 visits: %v", err)
	}
	if err := ReadYAML(shared(1300), &some); !errors.Is(err, errKeys) {
		t.Errorf("52,000 visits: %v", err)
	}
	// The whole tag stands in the error of each visit.
	tags := "x: &a [!" + strings.Repeat("t", 40000) + " a]\nb: [" + strings.Repeat("*a, ", 1000) + "]\n"
	var numbers struct{ B [][]int }
	if err := ReadYAML([]byte(tags), &numbers); !errors.Is(err, errKeys) {
		t.Errorf("a long tag, 1,000 times: %.200v", err)
	}
}

// A merge goes over all the keys inside it, those of the merges inside it as well. A file with a merge or two is read.
func TestMerges(t *testing.T) {
	merges := func(levels, mappings int) []byte { // of 50 keys each
		var b strings.Builder
		b.WriteString("a: " + strings.Repeat("{<<: ", levels) + "[")
		for i := range mappings {
			b.WriteString("{" + numbered(50, "k"+strconv.Itoa(i)+"_%: 1, ") + "}, ")
		}
		b.WriteString("]" + strings.Repeat("}", levels) + "\n")
		return []byte(b.String())
	}
	var some struct{ A map[string]int }
	if err := ReadYAML(merges(2, 100), &some); err != nil || len(some.A) != 5000 {
		t.Errorf("5,000 keys through two merges: %d, %v", len(some.A), err)
	}
	if err := ReadYAML(merges(400, 100), &some); !errors.Is(err, errKeys) {
		t.Errorf("5,000 keys through 400 merges: %v", err)
	}
	long := "a: " + strings.Repeat("{<<: ", 400) + "{? " + strings.Repeat("1", 100000) + " : 1}" + strings.Repeat("}", 400) + "\n"
	if err := ReadYAML([]byte(long), &some); !errors.Is(err, errKeys) {
		t.Errorf("a long key through 400 merges: %.200v", err)
	}
	behind := "x: &a {" + numbered(5000, "k%: 1, ") + "}\na: " + strings.Repeat("{<<: ", 2000) + "*a" + strings.Repeat("}", 2000) + "\n"
	if err := ReadYAML([]byte(behind), &some); !errors.Is(err, errKeys) {
		t.Errorf("a reference to 5,000 keys inside 2,000 merges: %v", err)
	}
	shared := "x: &a {k: 1, l: 2, m: 3}\na:\n" + numbered(1000, "  b%: {<<: *a, n: 4}\n")
	var each struct{ A map[string]map[string]int }
	if err := ReadYAML([]byte(shared), &each); err != nil || len(each.A) != 1000 || each.A["b999"]["m"] != 3 {
		t.Errorf("1,000 entries that merge one block: %d, %v", len(each.A), err)
	}
}

// The error of a file with many wrong values names the first few.
func TestWrongValues(t *testing.T) {
	var numbers struct{ A []int }
	for n, want := range map[int]int{3: 3, maxErrors: maxErrors, 1000: maxErrors} {
		err := ReadYAML([]byte("a: ["+strings.Repeat("x, ", n)+"]\n"), &numbers)
		var all *yaml.LoadErrors
		if !errors.As(err, &all) || len(all.Errors) != want {
			t.Errorf("%d wrong values: %.300v", n, err)
		}
	}
}

// A name costs by its length: the readers compare names of one length up to their end, and the check goes over them.
func TestLongNames(t *testing.T) {
	const n = 20000 // short ones of them are read
	long := strings.Repeat("x", 380)
	for name, src := range map[string]string{
		"keys":                  numbered(n, long+"% = 1\n"),
		"keys of a table":       "[t]\n" + numbered(n, long+"% = 1\n"),
		"tables":                numbered(n, "["+long+"%]\n"),
		"array tables":          numbered(n, "[["+long+"%]]\n"),
		"the last of a key":     numbered(n, "a."+long+"% = 1\n"),
		"one inline table":      "t = {" + numbered(n, long+"% = 1, ") + "z = 1}\n",
		"names of array tables": "[[p]]\n" + numbered(3000, "[[p."+strings.Repeat(long, 5)+"%]]\n") + strings.Repeat("[[p]]\n", 5000),
	} {
		var v map[string]any
		if t0, err := time.Now(), ReadTOML([]byte(src), &v); !errors.Is(err, errKeys) {
			t.Errorf("TOML, %s: read in %s, %v", name, time.Since(t0), err)
		}
	}
	var none struct{ Z int }
	refs := "]\nb: &b [" + strings.Repeat("*a, ", 1000) + "]\nc: [" + strings.Repeat("*b, ", 900) + "]\n"
	text := strings.Repeat("x", 250000)
	for name, src := range map[string]string{
		"keys":                               "m:\n" + numbered(n, "  "+long+"%: 1\n"),
		"a key at each reference":            "a: &a [{? " + text + " : 1}" + refs,
		"a reference for a key, at each one": "x: &" + text + " k\na: &a [{? *" + text + " : 1}" + refs,
		"a number at each reference":         "a: &a [" + strings.Repeat("1", 250000) + refs,
		"a tag at each reference":            "a: &a [!!" + text + " 1" + refs,
	} {
		if err := ReadYAML([]byte(src), &none); !errors.Is(err, errKeys) {
			t.Errorf("YAML, %s: %.200v", name, err)
		}
	}
	// The reader works longer on a number and on a binary text than on another.
	some := "]\nb: [" + strings.Repeat("*a, ", 400) + "]\n"
	for text, want := range map[string]error{strings.Repeat("1", 100000): errKeys, "!!binary " + strings.Repeat("aaaa", 25000): errKeys, strings.Repeat("a", 100000): nil} {
		if err := ReadYAML([]byte("a: &a ["+text+some), &none); !errors.Is(err, want) {
			t.Errorf("YAML, 400 times %.12s…: %.200v, want %v", text, err, want)
		}
	}
	// These have few keys to compare.
	if err := ReadTOML([]byte("t = ["+numbered(n, "{"+long+"% = 1}, ")+"]\n"), &none); err != nil {
		t.Errorf("TOML, long keys of tables in a list: %v", err)
	}
	var b strings.Builder
	for i := range 1500 {
		fmt.Fprintf(&b, "%s: 1\n", strings.Repeat("x", 100+i))
	}
	if err := ReadYAML([]byte(b.String()), &none); err != nil {
		t.Errorf("YAML, keys of different lengths: %v", err)
	}
	// The count says nothing about the name of the table here: going over it at each list took 4.6 s in a file of 2.6 MB.
	t0 := time.Now()
	err := ReadTOML([]byte("["+strings.Repeat(text, 30)+"]\nx = ["+strings.Repeat("[],", 199000)+"]\n"), &none)
	if d := time.Since(t0); err != nil || d > 10*time.Second {
		t.Errorf("TOML, lists under a long name: %s, %v", d, err)
	}
}

// A file with more marks than maxMarks is refused before its reader makes a node for each value, by both ways to read one.
func TestManyMarks(t *testing.T) {
	var none struct{}
	for name, unit := range map[string]string{"empty pairs": ":,", "values": "1,", "keys": "a:,", "question marks": "?,", "lists": "[],", "tabs": "-\t,"} {
		src := []byte("a: [" + strings.Repeat(unit, maxMarks/strings.Count(unit, ",")+1) + "]\n")
		if err := ReadYAML(src, &none); !errors.Is(err, errMarks) {
			t.Errorf("%s: %.200v", name, err)
		}
		if _, err := Parse("pnpm-lock.yaml", src, nil); !errors.Is(err, errMarks) {
			t.Errorf("%s, pnpm-lock.yaml: %.200v", name, err)
		}
	}
	for _, end := range []string{"\n", "\r", "\u0085", "\u2028", "\u2029"} {
		if err := ReadYAML([]byte("a:"+end+strings.Repeat("-"+end, maxMarks)), &none); !errors.Is(err, errMarks) {
			t.Errorf("empty entries, %q: %.200v", end, err)
		}
	}
	if err := ReadYAML([]byte("a: "+strings.Repeat("\u00c5\u0445", maxMarks)+"\n"), &none); err != nil { // C3 85, D1 85
		t.Errorf("letters that end in the byte of a line end: %.200v", err)
	}
	// Just under the limit it is read, here as a text that holds the marks and makes no values.
	under := "a: '" + strings.Repeat(",", maxMarks-2) + "'\n"
	if err := ReadYAML([]byte(under), &none); err != nil {
		t.Errorf("at the limit: %.200v", err)
	}
	if _, err := Parse("pnpm-lock.yaml", []byte(under), nil); err != nil {
		t.Errorf("at the limit, pnpm-lock.yaml: %.200v", err)
	}
	if err := ReadYAML([]byte("b"+under+"\n"), &none); !errors.Is(err, errMarks) {
		t.Errorf("one over the limit: %.200v", err)
	}
	// Dashes and colons inside of a text are in honest files: few of them count.
	if err := ReadYAML([]byte("a: "+strings.Repeat("-a", maxMarks)+"\n"), &none); err != nil {
		t.Errorf("one long name with dashes: %.200v", err)
	}
}

// Directives for tags are refused behind every end of a line and in both encodings. A file that only names one is read.
func TestPlainYAML(t *testing.T) {
	wide := func(order binary.AppendByteOrder, s string) string {
		var b []byte
		for _, u := range utf16.Encode([]rune("\ufeff" + s)) {
			b = order.AppendUint16(b, u)
		}
		return string(b)
	}
	const src = "%TAG !e! tag:example.org,2026:\n---\na: !e!x 1\n"
	refused := []string{src, "\ufeff" + src, wide(binary.LittleEndian, src), wide(binary.BigEndian, src), "a: \"%TAG\" # %TAG\n...\n" + src}
	for _, end := range []string{"\n", "\r", "\r\n", "\u0085", "\u2028", "\u2029"} {
		refused = append(refused, "# c"+end+src)
	}
	for _, s := range refused {
		var v any
		if err := ReadYAML([]byte(s), &v); !errors.Is(err, errTags) {
			t.Errorf("%q: %v", s, err)
		}
		if _, err := Parse("pnpm-lock.yaml", []byte(s), nil); !errors.Is(err, errTags) {
			t.Errorf("pnpm-lock.yaml, %q: %v", s, err)
		}
	}
	for _, s := range []string{"# %TAG is not used\na: b\n", "a: b # %TAG\n", "a: b\nc: image:%TAG%\n", wide(binary.LittleEndian, "a: b\n"), wide(binary.BigEndian, "a: b\n"), "\ufeffa: b\n"} {
		var v map[string]string
		if err := ReadYAML([]byte(s), &v); err != nil || v["a"] != "b" {
			t.Errorf("%q: %v, %v", s, v, err)
		}
	}
}

func BenchmarkReadTOML(b *testing.B) {
	src := []byte(numbered(3000, "[[package]]\nname = \"a%\"\nversion = \"1.%.0\"\nsource = { registry = \"https://example.org/simple\" }\n"+
		"dependencies = [\n    { name = \"b%\" },\n]\nwheels = [\n    { url = \"https://example.org/a%.whl\", hash = \"sha256:00\", size = 1 },\n]\n\n"))
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := Parse("uv.lock", src, nil); err != nil {
			b.Fatal(err)
		}
	}
}

// Only a pnpm-lock.yaml may be longer than the other files in YAML: the largest one seen has 1.7 MB.
func TestMaxBytes(t *testing.T) {
	for p, want := range map[string]int64{"a/pnpm-lock.yaml": 4 << 20, ".ahto/deps.yaml": 1 << 20, ".github/dependabot.yml": 1 << 20, "go.mod": 1 << 20,
		"Pipfile": 1 << 20, "Cargo.toml": 1 << 20, "Cargo.lock": 8 << 20, "uv.lock": 8 << 20, "Pipfile.lock": 8 << 20, "web/package-lock.json": 8 << 20} {
		if got := MaxBytes(p); got != want {
			t.Errorf("%s: %d, want %d", p, got, want)
		}
	}
}

// The count follows the work of the TOML reader: where that takes four times as long for twice the file, so does the count.
func TestTOMLCountGrows(t *testing.T) {
	names := func(n int) string { // array tables with names of their own in each element, then elements without
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, "[[p]]\n[[p.a%d]]\n[[p.b%d]]\n", i, i)
		}
		return b.String() + strings.Repeat("[[p]]\n", n)
	}
	lists := func(n int) string {
		return "[t]\nx = [" + strings.Repeat("[],", 10*n) + "]\n" + strings.Repeat("[[p]]\n", n)
	}
	noName := func(n int) string { // the list is not one of the elements' own, though its key has their name
		return "[\"\".q]\np = [" + strings.Repeat("[],", 10*n) + "]\n" + strings.Repeat("[[p]]\n", n)
	}
	inElements := func(n int) string {
		return strings.Repeat("[[package]]\nx = [[], [], {a = 1}]\n", n) + "[m]\ny = [" + strings.Repeat("[],", 10*n) + "]\n" + strings.Repeat("[[z]]\n", n)
	}
	for name, form := range map[string]func(int) string{"names of array tables": names, "a list of lists under a table": lists, "a list under no name": noName, "lists in elements": inElements} {
		one, _, err1 := checkTOML([]byte(form(500)))
		two, most, err2 := checkTOML([]byte(form(1000)))
		if err1 != nil || err2 != nil || two < 7*one/2 || most == 0 {
			t.Errorf("%s: %d steps, %d for twice the size with %d held, %v, %v", name, one, two, most, err1, err2)
		}
	}
}

// checkTOML and checkYAML count what these versions of the readers do. With another one, look again at what its table of
// seen keys, its array tables and its check of a mapping's keys go over, then change the version here.
func TestCountedReaders(t *testing.T) {
	mod, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"github.com/pelletier/go-toml/v2 v2.4.3", "go.yaml.in/yaml/v4 v4.0.0"} {
		if !regexp.MustCompile(`(?m)^\s*(require )?` + regexp.QuoteMeta(want) + `(\s|$)`).Match(mod) {
			t.Errorf("go.mod has another version than %s: is the count in limits.go still right?", want)
		}
	}
}

// The same for TOML, where the dots of a key count as well.
func TestManyTOMLMarks(t *testing.T) {
	var all map[string]any
	for name, src := range map[string]string{
		"values": "x=[" + strings.Repeat("1,", maxTOMLMarks) + "1]\n", "a key": "a" + strings.Repeat(".a", maxTOMLMarks) + "=1\n",
		"a table": "[a" + strings.Repeat(".a", maxTOMLMarks) + "]\n", "pairs": "x={" + strings.Repeat("a=1,", maxTOMLMarks/2) + "a=1}\n",
	} {
		if err := ReadTOML([]byte(src), &all); !errors.Is(err, errTOMLMarks) {
			t.Errorf("%s: %.200v", name, err)
		}
	}
	under := "x='" + strings.Repeat(",", maxTOMLMarks-2) + "'\n"
	if err := ReadTOML([]byte(under), &all); err != nil {
		t.Errorf("at the limit: %.200v", err)
	}
	if err := ReadTOML([]byte(under+"\n"), &all); !errors.Is(err, errTOMLMarks) {
		t.Errorf("one over the limit: %.200v", err)
	}
}

// A composer.lock with a package that has no name or no version keeps the others.
func TestComposerEmptyPackages(t *testing.T) {
	ds, err := Parse("composer.lock", []byte(`{"packages":[{},{"name":"a/a","version":"v1.0.0"},{"name":"b/b"},{"version":"1"}],"packages-dev":[{},{"name":"c/c","version":"2.0.0"}]}`), nil)
	if err != nil || len(ds) != 2 || ds[0].Name != "a/a" || ds[0].Version != "1.0.0" || ds[0].Dev || ds[1].Name != "c/c" || !ds[1].Dev {
		t.Errorf("%+v, %v", ds, err)
	}
}

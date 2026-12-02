package enry

import (
	"bytes"
	"encoding/binary"
	"flag"
	"math"
	"os"
	"reflect"
	"slices"
	"testing"

	"github.com/go-enry/go-enry/v2/data"
)

var update = flag.Bool("update", false, "rewrite frequencies.bin from upstream's data package")

// encodeFrequencies writes upstream's tables in the layout decodeFrequencies reads.
func encodeFrequencies() []byte {
	var b bytes.Buffer
	b.WriteString(frequenciesMagic)
	float := func(f float64) { b.Write(binary.LittleEndian.AppendUint64(nil, math.Float64bits(f))) }
	uvarint := func(n int) { b.Write(binary.AppendUvarint(nil, uint64(n))) }
	str := func(s string) { uvarint(len(s)); b.WriteString(s) }
	sorted := func(m any) []string {
		keys := reflect.ValueOf(m).MapKeys()
		out := make([]string, len(keys))
		for i, k := range keys {
			out[i] = k.String()
		}
		slices.Sort(out)
		return out
	}

	float(data.TokensTotal)
	uvarint(len(data.LanguagesLogProbabilities))
	for _, name := range sorted(data.LanguagesLogProbabilities) {
		str(name)
		float(data.LanguagesLogProbabilities[name])
	}
	uvarint(len(data.TokensLogProbabilities))
	for _, name := range sorted(data.TokensLogProbabilities) {
		tokens := data.TokensLogProbabilities[name]
		str(name)
		uvarint(len(tokens))
		for _, token := range sorted(tokens) {
			str(token)
			float(tokens[token])
		}
	}
	return b.Bytes()
}

// TestFrequenciesMatchUpstream fails when frequencies.bin is not upstream's tables, for example
// after go-enry is upgraded: run it with -update to rewrite the file.
func TestFrequenciesMatchUpstream(t *testing.T) {
	want := encodeFrequencies()
	if *update {
		if err := os.WriteFile("frequencies.bin", want, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote frequencies.bin, %d bytes", len(want))
		return
	}
	if frequencies != string(want) {
		t.Fatal("frequencies.bin is not upstream's tables; run go test ./third_party/enry -run Frequencies -update")
	}
	nb := decodeFrequencies(frequencies)
	if nb.tokensTotal != data.TokensTotal ||
		!reflect.DeepEqual(nb.languagesLogProbabilities, data.LanguagesLogProbabilities) ||
		!reflect.DeepEqual(nb.tokensLogProbabilities, data.TokensLogProbabilities) {
		t.Fatal("decoded tables differ from upstream's")
	}
}

// TestClassifierMatchesUpstream checks that the lazy classifier ranks candidates as upstream's
// does, on contents that reach the classifier.
func TestClassifierMatchesUpstream(t *testing.T) {
	upstream := &naiveBayes{
		languagesLogProbabilities: data.LanguagesLogProbabilities,
		tokensLogProbabilities:    data.TokensLogProbabilities,
		tokensTotal:               data.TokensTotal,
	}
	cases := []struct {
		content    string
		candidates []string
	}{
		{"#include <stdio.h>\nint main(void) { printf(\"hi\"); return 0; }\n", []string{"C", "C++", "Objective-C"}},
		{"@interface Foo : NSObject\n- (void)bar;\n@end\n", []string{"C", "C++", "Objective-C"}},
		{"template <typename T> class Box { T v; };\n", []string{"C", "C++", "Objective-C"}},
		{"", []string{"C", "C++"}},
		{"function f() { return 1 }\n", []string{"JavaScript", "TypeScript"}},
	}
	for _, c := range cases {
		got := getLanguagesBySpecificClassifier([]byte(c.content), c.candidates, defaultClassifier)
		want := getLanguagesBySpecificClassifier([]byte(c.content), c.candidates, upstream)
		if !slices.Equal(got, want) {
			t.Errorf("%q: got %v, upstream %v", c.content, got, want)
		}
	}
	if got := GetLanguage("x.h", []byte("@interface Foo : NSObject\n@end\n")); got != "Objective-C" {
		t.Errorf("GetLanguage(x.h, objc) = %q, want Objective-C", got)
	}
}

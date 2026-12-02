package enry

import (
	_ "embed"
	"math"
	"sync"
)

// frequencies holds the classifier's tables, written from upstream's data package by
// frequencies_test.go (go test ./third_party/enry -run Frequencies -update). Its layout, all
// integers unsigned varints and all floats 8 bytes little-endian:
//
//	magic        "ahto-enry-nb/1\n"
//	tokensTotal  float64
//	n            languages in LanguagesLogProbabilities, then n times: name, float64
//	m            languages in TokensLogProbabilities, then m times: name, k, then k times: token, float64
//
// A string is its length, then its bytes. Names and tokens are sorted, so the file is the same
// on every run.
//
//go:embed frequencies.bin
var frequencies string

const frequenciesMagic = "ahto-enry-nb/1\n"

// lazyClassifier is the default classifier: upstream's naiveBayes, built from frequencies the
// first time it classifies.
type lazyClassifier struct{}

var naiveBayesTables = sync.OnceValue(func() *naiveBayes { return decodeFrequencies(frequencies) })

func (lazyClassifier) classify(content []byte, candidates map[string]float64) []string {
	return naiveBayesTables().classify(content, candidates)
}

// decodeFrequencies reads the tables. Names and tokens are substrings of b, which is never
// changed, so decoding allocates only the maps. It panics on a malformed file: the file is
// embedded, and the test decodes it.
func decodeFrequencies(b string) *naiveBayes {
	if len(b) < len(frequenciesMagic) || b[:len(frequenciesMagic)] != frequenciesMagic {
		panic("enry: frequencies.bin has the wrong header")
	}
	i := len(frequenciesMagic)
	uvarint := func() int {
		v, n := 0, 0
		for shift := 0; ; shift += 7 {
			c := b[i+n]
			n++
			v |= int(c&0x7f) << shift
			if c < 0x80 {
				break
			}
		}
		i += n
		return v
	}
	float := func() float64 {
		var u uint64
		for j := 7; j >= 0; j-- {
			u = u<<8 | uint64(b[i+j])
		}
		i += 8
		return math.Float64frombits(u)
	}
	str := func() string {
		n := uvarint()
		s := b[i : i+n]
		i += n
		return s
	}

	nb := &naiveBayes{tokensTotal: float()}
	n := uvarint()
	nb.languagesLogProbabilities = make(map[string]float64, n)
	for range n {
		name := str()
		nb.languagesLogProbabilities[name] = float()
	}
	m := uvarint()
	nb.tokensLogProbabilities = make(map[string]map[string]float64, m)
	for range m {
		name := str()
		k := uvarint()
		tokens := make(map[string]float64, k)
		for range k {
			token := str()
			tokens[token] = float()
		}
		nb.tokensLogProbabilities[name] = tokens
	}
	if i != len(b) {
		panic("enry: frequencies.bin has bytes after its tables")
	}
	return nb
}

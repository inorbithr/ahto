package deps

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/mod/semver"
)

// Range is one OSV range of an affected package: its type (SEMVER, ECOSYSTEM; GIT ranges
// are commits and are not read here) and its events.
type Range struct {
	Type   string
	Events []Event
}

// Event is one OSV range event: introduced, fixed, last_affected or limit, and its version.
type Event struct {
	Kind  string
	Value string
}

// Rule names how a version was compared, so a finding can say it.
func Rule(ecosystem string) string {
	switch ecosystem {
	case Go, NPM, Crates, Actions, Mise:
		return "semver"
	case PyPI:
		return "pep440"
	case Linux:
		return "kernel"
	}
	return "generic"
}

// Compare orders two versions of a package in ecosystem: negative when a is older, zero
// when equal, positive when newer. "0" is older than every version, as OSV says.
func Compare(ecosystem, a, b string) int {
	if a == b {
		return 0
	}
	if a == "0" {
		return -1
	}
	if b == "0" {
		return 1
	}
	switch Rule(ecosystem) {
	case "semver":
		sa, sb := "v"+strings.TrimPrefix(a, "v"), "v"+strings.TrimPrefix(b, "v")
		if semver.IsValid(sa) && semver.IsValid(sb) {
			if c := semver.Compare(sa, sb); c != 0 {
				return c
			}
			return strings.Compare(sa, sb) // differ only in build metadata
		}
	case "kernel":
		ka, oka := ParseKernel(a)
		kb, okb := ParseKernel(b)
		if oka && okb {
			return slices.Compare(ka[:], kb[:])
		}
	case "pep440":
		pa, oka := parsePEP440(a)
		pb, okb := parsePEP440(b)
		if oka && okb {
			return pa.compare(pb)
		}
	}
	return compareGeneric(a, b)
}

// Linux is the ecosystem the kernel CNA's OSV records give the kernel's own releases.
const Linux = "Linux"

var kernelRe = regexp.MustCompile(`^v?(\d+)\.(\d+)(?:\.(\d+))?(?:-?rc(\d+))?$`)

// ParseKernel reads a kernel release such as 6.19.0, 7.2.10, 6.6 or 7.3-rc2 as four numbers
// that order as the releases do: major, minor, patch and a last number that is the rc
// number for a release candidate and a large one for the release, so -rc releases sort
// before their release. ok is false for anything else.
func ParseKernel(s string) (v [4]int, ok bool) {
	m := kernelRe.FindStringSubmatch(strings.ToLower(strings.TrimSpace(s)))
	if m == nil {
		return v, false
	}
	for i := range 3 {
		v[i], _ = strconv.Atoi(m[i+1])
	}
	v[3] = 1 << 30
	if m[4] != "" {
		v[3], _ = strconv.Atoi(m[4])
	}
	return v, true
}

// Affected says whether version of a package is affected by an advisory's ranges and
// explicit versions, and the version that fixes it when one is known: the lowest fixed
// event above it.
func Affected(ecosystem, version string, ranges []Range, versions []string) (bool, string) {
	affected := false
	for _, v := range versions {
		if v == version || Compare(ecosystem, v, version) == 0 {
			affected = true
			break
		}
	}
	fixed := ""
	for _, r := range ranges {
		if r.Type == "GIT" {
			continue
		}
		events := slices.Clone(r.Events)
		slices.SortStableFunc(events, func(x, y Event) int { return Compare(ecosystem, x.Value, y.Value) })
		in := false
		for _, e := range events {
			switch e.Kind {
			case "introduced":
				if Compare(ecosystem, version, e.Value) >= 0 {
					in = true
				}
			case "fixed":
				if Compare(ecosystem, version, e.Value) >= 0 {
					in = false
				}
			case "last_affected":
				if Compare(ecosystem, version, e.Value) > 0 {
					in = false
				}
			}
		}
		if !in {
			continue
		}
		affected = true
		for _, e := range events {
			if e.Kind == "fixed" && Compare(ecosystem, e.Value, version) > 0 {
				if fixed == "" || Compare(ecosystem, e.Value, fixed) < 0 {
					fixed = e.Value
				}
				break
			}
		}
	}
	return affected, fixed
}

// pep440 is a parsed Python version (PEP 440): epoch, release, pre-release, post and dev
// parts. A missing pre, post or dev part is kept as the value that sorts it right.
type pep440 struct {
	epoch   int
	release []int
	pre     [2]int // phase (0 a, 1 b, 2 rc; -1 dev-only release; 3 none) and number
	post    int    // -1 when none
	dev     int    // max when none
}

var pep440Re = regexp.MustCompile(`^v?(?:(\d+)!)?(\d+(?:\.\d+)*)` +
	`(?:[-_.]?(a|b|c|rc|alpha|beta|pre|preview)[-_.]?(\d*))?` +
	`(?:-(\d+)|[-_.]?(post|rev|r)[-_.]?(\d*))?` +
	`(?:[-_.]?(dev)[-_.]?(\d*))?(?:\+[a-z0-9._-]+)?$`)

func parsePEP440(s string) (pep440, bool) {
	m := pep440Re.FindStringSubmatch(strings.ToLower(strings.TrimSpace(s)))
	if m == nil {
		return pep440{}, false
	}
	num := func(s string) int { n, _ := strconv.Atoi(s); return n }
	v := pep440{epoch: num(m[1]), pre: [2]int{3, 0}, post: -1, dev: int(^uint(0) >> 1)}
	for p := range strings.SplitSeq(m[2], ".") {
		v.release = append(v.release, num(p))
	}
	for len(v.release) > 1 && v.release[len(v.release)-1] == 0 {
		v.release = v.release[:len(v.release)-1]
	}
	switch m[3] {
	case "a", "alpha":
		v.pre = [2]int{0, num(m[4])}
	case "b", "beta":
		v.pre = [2]int{1, num(m[4])}
	case "c", "rc", "pre", "preview":
		v.pre = [2]int{2, num(m[4])}
	}
	switch {
	case m[5] != "":
		v.post = num(m[5])
	case m[6] != "":
		v.post = num(m[7])
	}
	if m[8] != "" {
		v.dev = num(m[9])
		if m[3] == "" && v.post < 0 {
			v.pre = [2]int{-1, 0} // 1.0.dev1 sorts before 1.0a1
		}
	}
	return v, true
}

func (a pep440) compare(b pep440) int {
	if c := cmp.Compare(a.epoch, b.epoch); c != 0 {
		return c
	}
	if c := slices.Compare(a.release, b.release); c != 0 {
		return c
	}
	if c := cmp.Compare(a.pre[0], b.pre[0]); c != 0 {
		return c
	}
	if c := cmp.Compare(a.pre[1], b.pre[1]); c != 0 {
		return c
	}
	if c := cmp.Compare(a.post, b.post); c != 0 {
		return c
	}
	return cmp.Compare(a.dev, b.dev)
}

// qualifiers orders the words a version may carry, below a release (0) or above it.
var qualifiers = map[string]int{
	"dev": -7, "snapshot": -6, "alpha": -5, "a": -5, "beta": -4, "b": -4, "milestone": -3, "m": -3,
	"pre": -3, "preview": -3, "rc": -2, "cr": -2, "ga": 0, "final": 0, "release": 0,
	"sp": 1, "post": 1, "patch": 1, "p": 1,
}

// compareGeneric orders versions by their runs of digits (as numbers) and of letters (by
// the qualifiers above, then alphabetically), the way Maven, RubyGems and most others do
// close enough: 1.0 = 1.0.0, 1.0-rc1 < 1.0 < 1.0.1, 1.0.pre < 1.0.
func compareGeneric(a, b string) int {
	ta, tb := tokens(a), tokens(b)
	for i := 0; i < max(len(ta), len(tb)); i++ {
		var x, y token
		if i < len(ta) {
			x = ta[i]
		} else {
			x = pad(tb[i])
		}
		if i < len(tb) {
			y = tb[i]
		} else {
			y = pad(ta[i])
		}
		if c := x.compare(y); c != 0 {
			return c
		}
	}
	return 0
}

type token struct {
	num   int
	word  string
	isNum bool
}

// pad is what a shorter version is taken to have where the other goes on: a zero against
// a number, a plain release against a word.
func pad(t token) token {
	if t.isNum {
		return token{isNum: true}
	}
	return token{word: "release"}
}

func (t token) compare(u token) int {
	switch {
	case t.isNum && u.isNum:
		return cmp.Compare(t.num, u.num)
	case t.isNum: // a number after the release beats a qualifier: 1.0.1 > 1.0-rc1, 1.0.1 > 1.0-sp
		return 1
	case u.isNum:
		return -1
	}
	qt, okt := qualifiers[t.word]
	qu, oku := qualifiers[u.word]
	switch {
	case okt && oku:
		return cmp.Compare(qt, qu)
	case okt:
		return cmp.Compare(qt, -1) // an unknown word sorts just below a release
	case oku:
		return cmp.Compare(-1, qu)
	}
	return strings.Compare(t.word, u.word)
}

func tokens(s string) []token {
	s = strings.ToLower(strings.TrimPrefix(s, "v"))
	var out []token
	for i := 0; i < len(s); {
		c := s[i]
		j := i
		switch {
		case c >= '0' && c <= '9':
			for j < len(s) && s[j] >= '0' && s[j] <= '9' {
				j++
			}
			n, _ := strconv.Atoi(s[i:j])
			out = append(out, token{num: n, isNum: true})
		case c >= 'a' && c <= 'z':
			for j < len(s) && s[j] >= 'a' && s[j] <= 'z' {
				j++
			}
			out = append(out, token{word: s[i:j]})
		default:
			j++
		}
		i = j
	}
	// 1.0.0 and 1.0 are the same version, as are 1.0.0-rc1 and 1.0-rc1: drop the zeros
	// before the end or before a word, keeping the first part.
	trimmed := out[:0]
	for i, t := range out {
		if i > 0 && t.isNum && t.num == 0 {
			j := i
			for j < len(out) && out[j].isNum && out[j].num == 0 {
				j++
			}
			if j == len(out) || !out[j].isNum {
				continue
			}
		}
		trimmed = append(trimmed, t)
	}
	return trimmed
}

package query

import (
	"bytes"
	"cmp"
	"context"
	"path"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/inorbithr/ahto/src/filerole"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/safego"
	"github.com/inorbithr/ahto/src/secscan"
)

// Step D of atlas/rfc/0009: the code signals of a commit's files (src/secscan): secrets,
// dangerous calls and sensitive files.

// The bounds of a code scan. A file above MaxCodeFileBytes is not read (generated code,
// data, minified bundles); the scan stops at MaxCodeFiles files or MaxCodeBytes bytes read
// and says it is Truncated. torvalds/linux at v6.12 is about 88,000 files and 1.4 GB.
const (
	MaxCodeFileBytes = 1 << 20
	MaxCodeFiles     = 200_000
	MaxCodeBytes     = 2 << 30
)

// CodeScan is what a scan of a commit's files found.
type CodeScan struct {
	Files     int   `json:"files"`     // read and scanned
	Skipped   int   `json:"skipped"`   // not read: vendored, binary, an asset, minified or too big
	Bytes     int64 `json:"bytes"`     // read
	Truncated bool  `json:"truncated"` // a bound stopped the scan; some files were not read
	// Counted are the code signals that are counted, not listed: the audit rules (unsafe
	// blocks, transmute, Go's unsafe) that mark where to look rather than a fault, and
	// dangerous calls in tests. Most used rule first.
	Counted  []CodeCount `json:"counted,omitempty"`
	Findings []Finding   `json:"-"`
}

// CodeCount is how often one counted rule matched in a commit's files.
type CodeCount struct {
	RuleID     string `json:"rule_id"`
	Title      string `json:"title"`
	CWE        string `json:"cwe,omitempty"`
	Count      int    `json:"count"`
	Documented int    `json:"documented,omitempty"` // with the safety comment its language asks for
	InTests    int    `json:"in_tests,omitempty"`   // in a test file or a test region
}

// AsideSuppressedInCode is the Finding.Aside of a dangerous call whose line carries a
// reasoned linter comment, "//nolint:gosec // why" (secscan.Hit.Suppressed): a claim of the
// repository's author, so the call is set aside and still listed on request, never hidden.
// AsideReviewed is the Aside of a call with an "ahto-scan: reviewed <reason>" note
// (secscan.Hit.Reviewed), which is added after a per-call triage. Neither is graded.
const (
	AsideSuppressedInCode = "suppressed_in_code"
	AsideReviewed         = "reviewed"
)

// counted says whether a hit in a file of role is counted rather than listed.
func counted(h secscan.Hit, role string) bool {
	return h.Audit || h.Kind == secscan.KindDangerous && (h.InTest || role == filerole.Test)
}

// fixtureKeys finds the key and certificate files that only tests use: the paths of a key
// file (filerole.KeyFile) that filerole.KeyFixture gives away, or that a test file in the same
// folder names while no other file in that folder does. file(i) gives the path, blob, size
// and binary flag of the i-th file. Only the files of a folder that holds such a key are
// read, so a repository without keys, or with keys away from tests, pays nothing. A key that
// production code in its folder also names stays graded: only tests may set it aside.
func fixtureKeys(n int, file func(int) (string, git.OID, int64, bool), read func(git.OID) ([]byte, error)) map[string]bool {
	keys := map[string][]string{} // folder -> its key files not already known as fixtures
	var out map[string]bool
	for i := 0; i < n; i++ {
		p, _, _, _ := file(i)
		if !filerole.KeyFile(p) || filerole.VendorDir(p) {
			continue
		}
		if filerole.KeyFixture(p) != "" {
			if out == nil {
				out = map[string]bool{}
			}
			out[p] = true
			continue
		}
		keys[path.Dir(p)] = append(keys[path.Dir(p)], p)
	}
	if len(keys) == 0 {
		return out
	}
	byTest, byCode := map[string]bool{}, map[string]bool{} // key -> a test / other file names it
	for i := 0; i < n; i++ {
		p, oid, size, binary := file(i)
		names := keys[path.Dir(p)]
		if len(names) == 0 || binary || size > MaxCodeFileBytes || filerole.KeyFile(p) {
			continue
		}
		set := byCode
		if maybeTest(p) && filerole.IsTest(p, true) {
			set = byTest
		}
		if !slices.ContainsFunc(names, func(k string) bool { return !set[k] }) {
			continue // every key here is already known to be named by this kind of file
		}
		data, err := read(oid)
		if err != nil || len(data) > MaxCodeFileBytes {
			continue
		}
		for _, k := range names {
			if mentions(data, path.Base(k)) {
				set[k] = true
			}
		}
	}
	for k := range byTest {
		if !byCode[k] {
			if out == nil {
				out = map[string]bool{}
			}
			out[k] = true
		}
	}
	return out
}

// maybeTest is a cheap filter before filerole.IsTest regexps: every test file name or
// folder the role knows has "test" or "spec" in it.
func maybeTest(p string) bool {
	p = strings.ToLower(p)
	return strings.Contains(p, "test") || strings.Contains(p, "spec")
}

// mentions says whether data holds name as a whole file name: not the tail of a longer one
// ("my-key.pem" does not name "key.pem").
func mentions(data []byte, name string) bool {
	for off := 0; ; {
		i := bytes.Index(data[off:], []byte(name))
		if i < 0 {
			return false
		}
		i += off
		if i == 0 || !isNameByte(data[i-1]) {
			return true
		}
		off = i + 1
	}
}

func isNameByte(b byte) bool {
	return b == '_' || b == '-' || b == '.' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// WantsCode says whether kinds (empty for all) asks for a kind the code scan finds.
func WantsCode(kinds []string) bool {
	return len(kinds) == 0 || slices.ContainsFunc(kinds, func(k string) bool { return slices.Contains(CodeKinds, k) })
}

// skipRead says whether a file is not worth reading for code signals: a vendored copy
// (another project's code, scanned there), an asset, a minified bundle or a source map.
func skipRead(p, role string) bool {
	if role == filerole.Vendor || role == filerole.Asset {
		return true
	}
	l := strings.ToLower(p)
	return strings.HasSuffix(l, ".min.js") || strings.HasSuffix(l, ".min.css") || strings.HasSuffix(l, ".map") ||
		strings.HasSuffix(l, ".lock") || path.Base(l) == "package-lock.json"
}

// ScanCode reads the files of the repository at commit with read (a blob by its id) and
// finds their code signals. emit, when not nil, gets each finding as it is found, one at a
// time; an error from it stops the scan. One reader feeds workers that scan in parallel,
// since the blobs come through one stream. A finding in a test file (filerole.Test) is
// low: tests and fixtures hold fake keys and call what code should not on purpose. A code
// finding is Direct: it is in the repository's own files, not a dependency's.
func (r *Repo) ScanCode(ctx context.Context, commit git.OID, read func(git.OID) ([]byte, error), emit func(Finding) error) (*CodeScan, error) {
	from, args, err := r.filesOf(ctx, commit)
	if err != nil {
		return nil, err
	}
	type file struct {
		path, role string
		oid        git.OID
		size       int64 // -1 when the lake does not know it
		binary     bool
		data       []byte
	}
	var files []file
	err = r.e.Each(ctx, `WITH f AS (SELECT path, oid FROM (SELECT path, kind, oid FROM `+from+`)
  WHERE kind IN ('file', 'exec') AND path IS NOT NULL)
SELECT f.path, f.oid, b.size, b.is_binary FROM f
LEFT JOIN (SELECT blob_oid, any_value(size) AS size, any_value(is_binary) AS is_binary FROM blobs
  WHERE blob_oid IN (SELECT oid FROM f) GROUP BY blob_oid) b ON b.blob_oid = f.oid
ORDER BY f.path`, args, func(row []any) error {
		f := file{path: str(row[0]), oid: git.OID(str(row[1])), size: -1}
		if row[2] != nil {
			f.size = asInt64(row[2])
		}
		f.binary, _ = row[3].(bool)
		f.role = filerole.Of(f.path, "", false)
		files = append(files, f)
		return nil
	})
	if err != nil {
		return nil, err
	}

	fixtures := fixtureKeys(len(files), func(i int) (string, git.OID, int64, bool) {
		return files[i].path, files[i].oid, files[i].size, files[i].binary
	}, read)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cs := &CodeScan{}
	var mu sync.Mutex // cs and emit
	var failed error
	counts := map[string]*CodeCount{}
	add := func(f *file, h secscan.Hit) {
		if counted(h, f.role) {
			mu.Lock()
			defer mu.Unlock()
			c := counts[h.RuleID]
			if c == nil {
				c = &CodeCount{RuleID: h.RuleID, Title: h.Title, CWE: h.CWE}
				counts[h.RuleID] = c
			}
			c.Count++
			if h.Documented {
				c.Documented++
			}
			if h.InTest || f.role == filerole.Test {
				c.InTests++
			}
			return
		}
		x := Finding{Kind: h.Kind, Path: f.path, Line: h.Line, RuleID: h.RuleID, CWE: h.CWE, Title: h.Title, Fingerprint: h.Fingerprint}
		x.Severity = h.Severity
		if f.role == filerole.Test {
			x.Severity = "low"
		}
		x.AsideReason = h.Reason
		switch {
		case h.Reviewed:
			x.Aside = AsideReviewed // a triage note: listed on request, not counted
		case h.Suppressed:
			x.Aside = AsideSuppressedInCode // the author's reasoned //nolint:gosec: listed on request, not counted
		}
		if h.Kind == secscan.KindSecret || h.Kind == secscan.KindSensitive {
			x.Aside = filerole.NonProduct(f.path) // a key in a fixture is not a leak of the product
			if x.Aside == "" && fixtures[f.path] {
				x.Aside = filerole.AsideTests // a key only a test in its folder reads
			}
		}
		mu.Lock()
		defer mu.Unlock()
		cs.Findings = append(cs.Findings, x)
		if emit != nil && failed == nil {
			if err := emit(x); err != nil {
				failed = err
				cancel()
			}
		}
	}

	work := make(chan *file, 64)
	var wg sync.WaitGroup
	for range max(1, runtime.GOMAXPROCS(0)-1) {
		wg.Add(1)
		safego.Go("code scan worker", func() {
			defer wg.Done()
			for f := range work {
				for _, h := range secscan.Scan(f.path, f.data) {
					add(f, h)
				}
				f.data = nil
			}
		})
	}
	for i := range files {
		f := &files[i]
		if ctx.Err() != nil {
			break
		}
		if f.role == filerole.Vendor {
			cs.Skipped++
			continue // a vendored copy's key or call belongs to the project it came from
		}
		// A by-name hit is emitted at once, except pem-file: a certificate-only file is
		// not one, and the content read below says so, so that hit waits for it (no second read).
		pathHit, hasPath := secscan.Path(f.path)
		flush := func() {
			if hasPath {
				add(f, pathHit)
				hasPath = false
			}
		}
		if hasPath && pathHit.RuleID != "pem-file" {
			flush()
		}
		if skipRead(f.path, f.role) || f.binary || f.size > MaxCodeFileBytes {
			flush()
			cs.Skipped++
			continue
		}
		if cs.Files >= MaxCodeFiles || cs.Bytes >= MaxCodeBytes {
			flush()
			cs.Truncated = true
			break
		}
		data, err := read(f.oid)
		if err != nil {
			flush()
			if ctx.Err() != nil {
				break
			}
			cs.Skipped++ // a submodule's file, or a blob the mirror lost
			continue
		}
		if len(data) > MaxCodeFileBytes || secscan.Binary(data) {
			flush()
			cs.Skipped++
			continue
		}
		if hasPath && secscan.PublicCertOnly(data) {
			hasPath = false // a public certificate is normal in a repository
		}
		flush()
		cs.Files++
		cs.Bytes += int64(len(data))
		f.data = data
		select {
		case work <- f:
		case <-ctx.Done():
		}
	}
	close(work)
	wg.Wait()
	switch {
	case failed != nil:
		return nil, failed
	case ctx.Err() != nil:
		return nil, ctx.Err()
	}
	slices.SortFunc(cs.Findings, CompareRisk)
	for _, c := range counts {
		cs.Counted = append(cs.Counted, *c)
	}
	slices.SortFunc(cs.Counted, func(a, b CodeCount) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), strings.Compare(a.RuleID, b.RuleID))
	})
	return cs, nil
}

// WithCode is a copy of a with the findings of the code scan c among its own, riskiest
// first.
func (a *Analysis) WithCode(c *CodeScan) *Analysis {
	b := *a
	b.Code = c
	if c != nil && len(c.Findings) > 0 {
		b.Findings = slices.Concat(a.Findings, c.Findings)
		slices.SortStableFunc(b.Findings, CompareRisk)
	}
	return &b
}

// compareCode orders code findings of the same risk by where they are.
func compareCode(a, b Finding) int {
	return cmp.Or(strings.Compare(a.Kind, b.Kind), strings.Compare(a.Path, b.Path), cmp.Compare(a.Line, b.Line),
		strings.Compare(a.RuleID, b.RuleID))
}

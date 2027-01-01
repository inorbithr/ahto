package query

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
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
// data, minified bundles); the scan stops at MaxCodeFiles files or MaxCodeBytes bytes read, or
// once it has listed MaxCodeFindings, and says it is Truncated. torvalds/linux at v6.12 is about 88,000 files and 1.4 GB, and
// has 2,005 findings, the most of linux, kubernetes, elasticsearch and node (2026-12-31).
const (
	MaxCodeFileBytes = 1 << 20
	MaxCodeFiles     = 200_000
	MaxCodeBytes     = 2 << 30
	MaxCodeFindings  = 50_000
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
	cs, _, err := r.ScanCodeFrom(ctx, commit, nil, read, emit)
	return cs, err
}

// CodeFiles is what a code scan read in each file, so the scan of another commit of the same
// repository reads only the files it has not seen (ScanCodeFrom). A file is named by its path and
// its blob, which are all secscan.Scan looks at. What a finding becomes (its severity in a test,
// whether it counts, whether it is set aside) is not in it: that also depends on the other files
// of the commit. It does not change once a scan has returned it.
type CodeFiles struct {
	files    map[codeFileKey]codeFile
	hits     map[codeFileKey][]secscan.Hit // of the few files that have any; nil once they are too many
	hitBytes int64
}

// MaxCodeFilesBytes is the most a scan keeps for the next one, by CodeFiles.Size. The audit hits of a
// file have no limit of their own, so without this one a scan of files full of them would hold them all.
const MaxCodeFilesBytes = 32 << 20

// codeFileKey is the start of the SHA-256 of a file's blob id and path. The two strings would take
// most of the memory: 88,000 files is a large repository.
type codeFileKey [16]byte

// codeFile is what the read of a file decided.
type codeFile struct {
	size       int32 // bytes read, at most MaxCodeFileBytes
	skipped    bool  // read, and then binary or too big to scan
	publicCert bool  // secscan.PublicCertOnly, looked at only when the path alone is a hit
}

// newCodeFiles gives the map no size: most files of a commit can be vendored ones that never go in,
// and a map keeps its room.
func newCodeFiles() *CodeFiles {
	return &CodeFiles{files: map[codeFileKey]codeFile{}, hits: map[codeFileKey][]secscan.Hit{}}
}

func keyOfCodeFile(p string, oid git.OID) codeFileKey {
	h := sha256.Sum256([]byte(string(oid) + "\x00" + p))
	return codeFileKey(h[:16])
}

// Size is about the bytes k takes in memory.
func (k *CodeFiles) Size() int64 {
	if k == nil {
		return 0
	}
	return 50*int64(len(k.files)) + k.hitBytes // a map slot of 25 bytes with up to half of the slots empty
}

// addHits keeps the hits of the file key, or none of any file once they are too many.
func (k *CodeFiles) addHits(key codeFileKey, hits []secscan.Hit) {
	if k.hits == nil {
		return
	}
	k.hits[key] = hits
	// A hit is 136 bytes and its texts (the others are constants of the rules).
	k.hitBytes += 96 + 136*int64(cap(hits))
	for i := range hits {
		k.hitBytes += int64(len(hits[i].Fingerprint) + len(hits[i].Reason))
	}
	if k.hitBytes > MaxCodeFilesBytes {
		k.hits = nil
	}
}

// ScanCodeFrom is ScanCode that reads and scans only the files that are not in old, the files of
// an earlier scan of this repository (nil when there is none). It gives the same answer, and the
// files of this scan for the next one, nil when they weigh more than MaxCodeFilesBytes.
func (r *Repo) ScanCodeFrom(ctx context.Context, commit git.OID, old *CodeFiles, read func(git.OID) ([]byte, error), emit func(Finding) error) (*CodeScan, *CodeFiles, error) {
	if old == nil {
		old = &CodeFiles{}
	}
	from, args, err := r.filesOf(ctx, commit)
	if err != nil {
		return nil, nil, err
	}
	type file struct {
		path, role string
		oid        git.OID
		size       int64 // -1 when the lake does not know it
		binary     bool
		data       []byte
		key        codeFileKey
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
		return nil, nil, err
	}

	fixtures := fixtureKeys(len(files), func(i int) (string, git.OID, int64, bool) {
		return files[i].path, files[i].oid, files[i].size, files[i].binary
	}, read)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cs := &CodeScan{}
	next := newCodeFiles()
	var mu sync.Mutex // cs, emit and next.hits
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
				hits := secscan.Scan(f.path, f.data)
				if len(hits) > 0 {
					mu.Lock()
					next.addHits(f.key, hits)
					mu.Unlock()
				}
				for _, h := range hits {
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
		mu.Lock()
		listed := len(cs.Findings)
		mu.Unlock()
		if listed >= MaxCodeFindings { // the files the workers have are still listed
			cs.Truncated = true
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
		f.key = keyOfCodeFile(f.path, f.oid)
		seen, known := old.files[f.key]
		if !known {
			data, err := read(f.oid)
			if err != nil {
				flush()
				if ctx.Err() != nil {
					break
				}
				cs.Skipped++ // a submodule's file, or a blob the mirror lost: read again next time
				continue
			}
			if len(data) > MaxCodeFileBytes || secscan.Binary(data) {
				seen.skipped = true
			} else {
				seen.size, f.data = int32(len(data)), data
				seen.publicCert = hasPath && secscan.PublicCertOnly(data)
			}
		}
		next.files[f.key] = seen
		if seen.skipped {
			flush()
			cs.Skipped++
			continue
		}
		if seen.publicCert {
			hasPath = false // a public certificate is normal in a repository
		}
		flush()
		cs.Files++
		cs.Bytes += int64(seen.size)
		if known {
			if hits := old.hits[f.key]; len(hits) > 0 {
				mu.Lock()
				next.addHits(f.key, hits)
				mu.Unlock()
				for _, h := range hits {
					add(f, h)
				}
			}
			continue
		}
		select {
		case work <- f:
		case <-ctx.Done():
		}
	}
	close(work)
	wg.Wait()
	switch {
	case failed != nil:
		return nil, nil, failed
	case ctx.Err() != nil:
		return nil, nil, ctx.Err()
	}
	slices.SortFunc(cs.Findings, CompareRisk)
	for _, c := range counts {
		cs.Counted = append(cs.Counted, *c)
	}
	slices.SortFunc(cs.Counted, func(a, b CodeCount) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), strings.Compare(a.RuleID, b.RuleID))
	})
	if next.hits == nil || next.Size() > MaxCodeFilesBytes {
		next = nil
	}
	return cs, next, nil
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

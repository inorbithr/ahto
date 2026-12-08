// Package objstoretest is an in-memory S3 for tests of objstore and its callers. It checks
// what a real bucket checks: the Signature V4 of every request (query string included), the
// sha256 each request signed against its body, and the Content-MD5 of a part. Like R2 it
// refuses every x-amz-checksum-* header with 501 NotImplemented. It
// speaks HEAD, PUT, and the multipart verbs: create, upload part, list parts, list uploads,
// complete (with If-None-Match) and abort. No real credential is ever involved.
package objstoretest

import (
	"crypto/md5" //nolint:gosec // an S3 ETag of a part is its MD5
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/objstore"
)

// The bucket and credentials the fake accepts.
const (
	Bucket = "bkt"
	Access = "AKIATESTACCESS"
	Secret = "s3cr3t-do-not-print-fake-0123456789"
)

type part struct {
	size int
	etag string
	data []byte
}

type upload struct {
	key     string
	started int
	parts   map[int]part
}

// Fake is the bucket. Use it as an http.Handler.
type Fake struct {
	t       *testing.T
	mu      sync.Mutex
	objects map[string][]byte
	puts    []string
	uploads map[string]*upload
	calls   []string
	nextID  int
	fail    func(key string) bool
	// failStatus is the status a failing PUT answers (403 unless SetFailStatus says otherwise).
	failStatus int
	// opaqueETags makes a part's ETag something other than its md5, as an encrypting server does.
	opaqueETags bool
	// partPage and uploadPage cap one page of ListParts and ListMultipartUploads (0: the request's own).
	partPage, uploadPage int
	// completeCode, when set, makes Complete answer 200 with an <Error> of this code.
	completeCode string
	// ignoreIfNone makes Complete overwrite despite If-None-Match; denyDelete refuses DELETE with 403.
	ignoreIfNone, denyDelete bool
	// PartSizes records, per key, the sizes of the parts of the last completed upload.
	partSizes map[string][]int
	// token, when set, is the session token every request must carry and sign.
	token string
	// creds, when set, replace Creds as the pair the fake accepts.
	creds *objstore.Credentials
	// tokens counts the session tokens requests carried; seen the requests that matched token.
	tokens map[string]int
	seen   int
}

// RequireToken makes the fake refuse any request that lacks this signed x-amz-security-token.
func (f *Fake) RequireToken(tok string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.token = tok
}

// Tokens counts the session tokens the requests carried, and Seen the requests that carried
// the required one.
func (f *Fake) Tokens() map[string]int {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]int{}
	for k, v := range f.tokens {
		out[k] = v
	}
	return out
}

// Seen is how many requests carried and signed the required session token.
func (f *Fake) Seen() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.seen
}

// New returns an empty bucket that reports signature and checksum faults on t.
func New(t *testing.T) *Fake {
	return &Fake{t: t, failStatus: http.StatusForbidden, objects: map[string][]byte{}, uploads: map[string]*upload{}, partSizes: map[string][]int{}}
}

// SetCreds makes the fake accept this key pair instead of Creds (a pair derived from a token).
func (f *Fake) SetCreds(c objstore.Credentials) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.creds = &c
}

// Creds are the credentials the fake accepts.
func Creds() objstore.Credentials {
	return objstore.Credentials{AccessKeyID: Access, SecretAccessKey: Secret}
}

// SetFail makes every PUT of a key (or a part of it) for which fn is true answer 403.
func (f *Fake) SetFail(fn func(key string) bool) { f.SetFailStatus(http.StatusForbidden, fn) }

// SetFailStatus is SetFail with the status to answer; nil fn clears it.
func (f *Fake) SetFailStatus(status int, fn func(key string) bool) {
	f.mu.Lock()
	f.fail, f.failStatus = fn, status
	f.mu.Unlock()
}

// IgnoreIfNoneMatch makes CompleteMultipartUpload ignore If-None-Match, as a server that lacks it.
func (f *Fake) IgnoreIfNoneMatch(v bool) {
	f.mu.Lock()
	f.ignoreIfNone = v
	f.mu.Unlock()
}

// DenyDelete makes DELETE of an object answer 403, as temporary publish credentials do.
func (f *Fake) DenyDelete(v bool) {
	f.mu.Lock()
	f.denyDelete = v
	f.mu.Unlock()
}

// OpaqueETags gives every part an ETag that is not its md5, so a listing cannot prove a part.
func (f *Fake) OpaqueETags(v bool) {
	f.mu.Lock()
	f.opaqueETags = v
	f.mu.Unlock()
}

// SetPageSizes caps the parts of one ListParts page and the uploads of one
// ListMultipartUploads page, so a caller must follow the markers (0: no cap).
func (f *Fake) SetPageSizes(parts, uploads int) {
	f.mu.Lock()
	f.partPage, f.uploadPage = parts, uploads
	f.mu.Unlock()
}

// FailComplete makes CompleteMultipartUpload answer 200 with an <Error> body of this code
// (S3 does this for a failure after it started the answer); "" clears it.
func (f *Fake) FailComplete(code string) {
	f.mu.Lock()
	f.completeCode = code
	f.mu.Unlock()
}

// NewUpload opens an upload of an object name with no parts and returns its id; an upload
// opened later counts as newer.
func (f *Fake) NewUpload(name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	id := "seed" + strconv.Itoa(f.nextID)
	f.uploads[id] = &upload{key: name, started: f.nextID, parts: map[int]part{}}
	return id
}

// SeedPartIn plants a part in a given upload.
func (f *Fake) SeedPartIn(id string, n int, data []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uploads[id].parts[n] = f.mkPart(data)
}

// Obj returns a stored object.
func (f *Fake) Obj(k string) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.objects[k]
	return b, ok
}

// Keys returns every stored key, and the keys of the whole-object writes in order.
func (f *Fake) Keys() (all, puts []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k := range f.objects {
		all = append(all, k)
	}
	sort.Strings(all)
	return all, append([]string(nil), f.puts...)
}

// ResetPuts forgets the recorded writes.
func (f *Fake) ResetPuts() {
	f.mu.Lock()
	f.puts = nil
	f.mu.Unlock()
}

// Calls returns the multipart calls seen so far, such as "create k", "part k 2", "list k",
// "complete k", "abort k".
func (f *Fake) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// PartSizes returns the sizes of the parts that were completed into key.
func (f *Fake) PartSizes(key string) []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.partSizes[key]...)
}

// OpenUploads is the number of uploads neither completed nor aborted.
func (f *Fake) OpenUploads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.uploads)
}

// SeedPart plants a part of an open upload, as an earlier run would have left it.
func (f *Fake) SeedPart(key string, n int, data []byte) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for id, u := range f.uploads {
		if u.key == key {
			u.parts[n] = f.mkPart(data)
			return id
		}
	}
	f.nextID++
	id := "seed" + strconv.Itoa(f.nextID)
	f.uploads[id] = &upload{key: key, started: f.nextID, parts: map[int]part{n: f.mkPart(data)}}
	return id
}

func (f *Fake) mkPart(data []byte) part {
	m := md5.Sum(data) //nolint:gosec // see import
	etag := `"` + hex.EncodeToString(m[:]) + `"`
	if f.opaqueETags {
		etag = `"opaque-` + etag[1:]
	}
	return part{len(data), etag, data}
}

func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		// The client gave up mid-body (a cancelled upload): nothing arrived to judge.
		return
	}
	if !f.verify(r, body) {
		http.Error(w, "SignatureDoesNotMatch", http.StatusForbidden)
		return
	}
	// R2 (2026-12-08): "Header 'x-amz-checksum-sha256' with value ... not implemented".
	for h, v := range r.Header {
		if lh := strings.ToLower(h); strings.HasPrefix(lh, "x-amz-checksum-") || lh == "x-amz-sdk-checksum-algorithm" {
			http.Error(w, "<Error><Code>NotImplemented</Code><Message>Header '"+lh+"' with value '"+v[0]+"' not implemented</Message></Error>", http.StatusNotImplemented)
			return
		}
	}
	if sum := r.Header.Get("Content-Md5"); sum != "" {
		m := md5.Sum(body) //nolint:gosec // see import
		if sum != base64.StdEncoding.EncodeToString(m[:]) {
			http.Error(w, "<Error><Code>BadDigest</Code></Error>", http.StatusBadRequest)
			return
		}
	}
	key := strings.TrimPrefix(r.URL.Path, "/"+Bucket)
	key = strings.TrimPrefix(key, "/")
	q := r.URL.Query()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil && r.Method == http.MethodPut && f.fail(key) {
		http.Error(w, "boom", f.failStatus)
		return
	}
	_, hasUploads := q["uploads"]
	switch {
	case r.Method == http.MethodGet && hasUploads:
		f.listUploads(w, q)
	case r.Method == http.MethodPost && hasUploads:
		f.nextID++
		id := "up" + strconv.Itoa(f.nextID)
		f.uploads[id] = &upload{key: key, started: f.nextID, parts: map[int]part{}}
		f.calls = append(f.calls, "create "+key)
		_, _ = io.WriteString(w, "<InitiateMultipartUploadResult><UploadId>"+id+"</UploadId></InitiateMultipartUploadResult>")
	case q.Get("uploadId") != "":
		f.upload(w, r, key, q, body)
	case r.Method == http.MethodHead:
		b, ok := f.objects[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	case r.Method == http.MethodGet:
		b, ok := f.objects[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(b)
	case r.Method == http.MethodDelete:
		if f.denyDelete {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		delete(f.objects, key)
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPut:
		if _, ok := f.objects[key]; ok && r.Header.Get("If-None-Match") == "*" {
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		f.objects[key] = body
		f.puts = append(f.puts, key)
	default:
		http.Error(w, "unsupported", http.StatusBadRequest)
	}
}

func (f *Fake) listUploads(w http.ResponseWriter, q url.Values) {
	prefix := q.Get("prefix")
	type entry struct {
		id string
		u  *upload
	}
	var list []entry
	for id, u := range f.uploads {
		if strings.HasPrefix(u.key, prefix) {
			list = append(list, entry{id, u})
		}
	}
	// S3 lists by object name, then by start time.
	sort.Slice(list, func(i, j int) bool {
		if list[i].u.key != list[j].u.key {
			return list[i].u.key < list[j].u.key
		}
		return list[i].u.started < list[j].u.started
	})
	if km := q.Get("key-marker"); km != "" {
		after := 0
		for i, e := range list {
			switch {
			case e.u.key < km:
				after = i + 1
			case e.u.key == km && q.Get("upload-id-marker") != "":
				if e.id == q.Get("upload-id-marker") {
					after = i + 1
				}
			case e.u.key == km:
				after = i + 1
			}
		}
		list = list[after:]
	}
	trunc := f.uploadPage > 0 && len(list) > f.uploadPage
	if trunc {
		list = list[:f.uploadPage]
	}
	var b strings.Builder
	b.WriteString("<ListMultipartUploadsResult>")
	for _, e := range list {
		fmt.Fprintf(&b, "<Upload><Key>%s</Key><UploadId>%s</UploadId><Initiated>%010d</Initiated></Upload>", e.u.key, e.id, e.u.started)
	}
	fmt.Fprintf(&b, "<IsTruncated>%v</IsTruncated>", trunc)
	if trunc {
		last := list[len(list)-1]
		fmt.Fprintf(&b, "<NextKeyMarker>%s</NextKeyMarker><NextUploadIdMarker>%s</NextUploadIdMarker>", last.u.key, last.id)
	}
	b.WriteString("</ListMultipartUploadsResult>")
	_, _ = io.WriteString(w, b.String())
}

func (f *Fake) upload(w http.ResponseWriter, r *http.Request, key string, q url.Values, body []byte) {
	id := q.Get("uploadId")
	u := f.uploads[id]
	if u == nil || u.key != key {
		http.Error(w, "<Error><Code>NoSuchUpload</Code></Error>", http.StatusNotFound)
		return
	}
	switch r.Method {
	case http.MethodPut:
		n, _ := strconv.Atoi(q.Get("partNumber"))
		if n < 1 || n > 10000 {
			http.Error(w, "InvalidArgument", http.StatusBadRequest)
			return
		}
		if r.Header.Get("Content-Md5") == "" {
			http.Error(w, "<Error><Code>InvalidRequest</Code><Message>send Content-MD5 with every part</Message></Error>", http.StatusBadRequest)
			return
		}
		p := f.mkPart(body)
		u.parts[n] = p
		f.calls = append(f.calls, fmt.Sprintf("part %s %d", key, n))
		w.Header().Set("ETag", p.etag)
	case http.MethodGet:
		f.calls = append(f.calls, "list "+key)
		marker, _ := strconv.Atoi(q.Get("part-number-marker"))
		max, _ := strconv.Atoi(q.Get("max-parts"))
		if f.partPage > 0 && (max <= 0 || f.partPage < max) {
			max = f.partPage
		}
		var nums []int
		for n := range u.parts {
			if n > marker {
				nums = append(nums, n)
			}
		}
		sort.Ints(nums)
		trunc := max > 0 && len(nums) > max
		if trunc {
			nums = nums[:max]
		}
		var b strings.Builder
		b.WriteString("<ListPartsResult>")
		for _, n := range nums {
			p := u.parts[n]
			fmt.Fprintf(&b, "<Part><PartNumber>%d</PartNumber><Size>%d</Size><ETag>%s</ETag></Part>", n, p.size, p.etag)
		}
		fmt.Fprintf(&b, "<IsTruncated>%v</IsTruncated>", trunc)
		if trunc {
			fmt.Fprintf(&b, "<NextPartNumberMarker>%d</NextPartNumberMarker>", nums[len(nums)-1])
		}
		b.WriteString("</ListPartsResult>")
		_, _ = io.WriteString(w, b.String())
	case http.MethodDelete:
		delete(f.uploads, id)
		f.calls = append(f.calls, "abort "+key)
		w.WriteHeader(http.StatusNoContent)
	case http.MethodPost:
		f.complete(w, r, key, id, u, body)
	}
}

func (f *Fake) complete(w http.ResponseWriter, r *http.Request, key, id string, u *upload, body []byte) {
	var c struct {
		Parts []struct {
			PartNumber int    `xml:"PartNumber"`
			ETag       string `xml:"ETag"`
		} `xml:"Part"`
	}
	if err := xml.Unmarshal(body, &c); err != nil || len(c.Parts) == 0 {
		http.Error(w, "MalformedXML", http.StatusBadRequest)
		return
	}
	if _, ok := f.objects[key]; ok && r.Header.Get("If-None-Match") == "*" && !f.ignoreIfNone {
		w.WriteHeader(http.StatusPreconditionFailed)
		return
	}
	if f.completeCode != "" {
		_, _ = io.WriteString(w, "<Error><Code>"+f.completeCode+"</Code></Error>")
		return
	}
	var all []byte
	var sizes []int
	for i, p := range c.Parts {
		have, ok := u.parts[p.PartNumber]
		if !ok || have.etag != p.ETag || p.PartNumber != i+1 {
			http.Error(w, "<Error><Code>InvalidPart</Code></Error>", http.StatusBadRequest)
			return
		}
		if have.size < 5<<20 && i != len(c.Parts)-1 {
			http.Error(w, "<Error><Code>EntityTooSmall</Code></Error>", http.StatusBadRequest)
			return
		}
		all = append(all, have.data...)
		sizes = append(sizes, have.size)
	}
	f.objects[key] = all
	f.puts = append(f.puts, key)
	f.partSizes[key] = sizes
	delete(f.uploads, id)
	f.calls = append(f.calls, "complete "+key)
	_, _ = io.WriteString(w, "<CompleteMultipartUploadResult></CompleteMultipartUploadResult>")
}

// verify recomputes the Signature V4 of r, with its query string, and checks the signed body hash.
func (f *Fake) verify(r *http.Request, body []byte) bool {
	sum := sha256.Sum256(body)
	hash := r.Header.Get("X-Amz-Content-Sha256")
	if hash != hex.EncodeToString(sum[:]) {
		f.t.Errorf("body of %s does not match its signed sha256", r.URL.Path)
		return false
	}
	auth := r.Header.Get("Authorization")
	tok := r.Header.Get("X-Amz-Security-Token")
	f.mu.Lock()
	if tok != "" {
		if f.tokens == nil {
			f.tokens = map[string]int{}
		}
		f.tokens[tok]++
	}
	need := f.token
	c := Creds()
	if f.creds != nil {
		c = *f.creds
	}
	f.mu.Unlock()
	if need != "" {
		if tok != need || !strings.Contains(auth, "x-amz-security-token") {
			f.t.Errorf("%s %s lacks the signed session token", r.Method, r.URL.Path)
			return false
		}
		f.mu.Lock()
		f.seen++
		f.mu.Unlock()
	}
	_, rest, _ := strings.Cut(auth, "SignedHeaders=")
	signed, _, _ := strings.Cut(rest, ",")
	h := http.Header{}
	for _, n := range strings.Split(signed, ";") {
		if n != "host" {
			h[http.CanonicalHeaderKey(n)] = r.Header.Values(n)
		}
	}
	ts, err := time.Parse("20060102T150405Z", r.Header.Get("X-Amz-Date"))
	if err != nil {
		return false
	}
	u := &url.URL{Host: r.Host, Path: r.URL.Path, RawQuery: r.URL.RawQuery}
	c.SessionToken = tok
	return auth == objstore.Authorization(c, "auto", "s3", r.Method, u, h, hash, ts)
}

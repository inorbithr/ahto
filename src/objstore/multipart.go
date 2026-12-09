package objstore

import (
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // the S3 part ETag and Content-MD5 are md5
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

// Multipart limits, as S3 and R2 document them: a part is 5 MiB to 5 GiB (the last may be
// smaller), an upload has at most 10,000 parts, and an object is at most 5 TiB.
const (
	MinPartSize = 5 << 20
	MaxPartSize = 5 << 30
	MaxParts    = 10000
	MaxObject   = 5 << 40
	// DefaultPartSize is 64 MiB. A 33 GB file (a lake built from a large repository) is then about 500
	// parts, far from the 10,000 cap; a lost part costs at most 64 MiB of resend; and a part
	// is held in memory once per object in flight (Jobs x 64 MiB), which a small host can
	// afford. The 10,000 part cap would reach 625 GiB at this size; past that the part
	// size grows (see partSize) up to the 5 TiB object limit.
	DefaultPartSize = 64 << 20
)

// querySep marks a query string inside the key handed to do, so do and its retry stay as
// they are. objectURL splits on it.
const querySep = "\x00"

// partSize is the part size for an object of size bytes: the client's (default 64 MiB),
// raised in whole MiB when that would need more than MaxParts parts.
func (c *Client) partSize(size int64) (int64, error) {
	ps := c.PartSize
	if ps <= 0 {
		ps = DefaultPartSize
	}
	if ps < MinPartSize || ps > MaxPartSize {
		return 0, fmt.Errorf("objstore: part size %d is outside %d..%d", ps, int64(MinPartSize), int64(MaxPartSize))
	}
	if size > MaxObject {
		return 0, fmt.Errorf("objstore: %d bytes is more than the %d byte object limit", size, int64(MaxObject))
	}
	if (size+ps-1)/ps > MaxParts {
		ps = (size/MaxParts + 1 + (1<<20 - 1)) &^ (1<<20 - 1)
	}
	if ps > MaxPartSize {
		return 0, fmt.Errorf("objstore: %d bytes needs parts over %d bytes", size, int64(MaxPartSize))
	}
	return ps, nil
}

// multipartThreshold is the size above which Put goes multipart: one part, by default.
func (c *Client) multipartThreshold() int64 {
	if c.MultipartThreshold > 0 {
		return c.MultipartThreshold
	}
	if c.PartSize > 0 {
		return c.PartSize
	}
	return DefaultPartSize
}

// query builds a canonical query string: names sorted, names and values escaped.
func query(kv ...string) string {
	type pair struct{ k, v string }
	var ps []pair
	for i := 0; i+1 < len(kv); i += 2 {
		ps = append(ps, pair{escape(kv[i]), escape(kv[i+1])})
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i].k < ps[j].k })
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.k + "=" + p.v
	}
	return strings.Join(out, "&")
}

// call sends one signed request with an in-memory body and returns the status and the start
// of the answer (up to 4 MiB; the XML answers of multipart are far smaller).
func (c *Client) call(ctx context.Context, method, key, q string, h http.Header, payload []byte) (int, []byte, error) {
	var open func() (io.ReadCloser, error)
	hash := ""
	var size []int64
	if payload != nil {
		open = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(payload)), nil }
		sum := sha256.Sum256(payload)
		hash = hex.EncodeToString(sum[:])
		size = []int64{int64(len(payload))}
	}
	resp, err := c.do(ctx, method, key+querySep+q, h, hash, open, size...)
	if err != nil {
		return 0, nil, cleanErr(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return resp.StatusCode, b, nil
}

// cleanErr hides the query separator that do leaves in a transport error's text (do is not
// changed here), showing "?" as the URL does. The error is still the same one for errors.Is
// and errors.As.
func cleanErr(err error) error {
	if err == nil || !strings.Contains(err.Error(), querySep) {
		return err
	}
	return &cleanedError{strings.ReplaceAll(err.Error(), querySep, "?"), err}
}

type cleanedError struct {
	msg string
	err error
}

func (e *cleanedError) Error() string { return e.msg }
func (e *cleanedError) Unwrap() error { return e.err }

func refused(op, key string, status int, body []byte) *Error {
	return &Error{Op: op, Key: key, Status: status, Body: snippet(bytes.NewReader(body))}
}

type partInfo struct {
	Number int
	Size   int64
	ETag   string
}

type listParts struct {
	Parts []struct {
		PartNumber int    `xml:"PartNumber"`
		Size       int64  `xml:"Size"`
		ETag       string `xml:"ETag"`
	} `xml:"Part"`
	IsTruncated bool `xml:"IsTruncated"`
	Next        int  `xml:"NextPartNumberMarker"`
}

// ListParts lists the parts the server holds for an upload id, all pages.
func (c *Client) ListParts(ctx context.Context, key, uploadID string) ([]partInfo, error) {
	var out []partInfo
	marker := 0
	for {
		q := query("uploadId", uploadID, "max-parts", "1000", "part-number-marker", strconv.Itoa(marker))
		st, b, err := c.call(ctx, "GET", key, q, nil, nil)
		if err != nil {
			return nil, err
		}
		if st/100 != 2 {
			return nil, refused("ListParts", key, st, b)
		}
		var lp listParts
		if err := xml.Unmarshal(b, &lp); err != nil {
			return nil, fmt.Errorf("objstore: ListParts %s: bad answer", key)
		}
		for _, p := range lp.Parts {
			out = append(out, partInfo{p.PartNumber, p.Size, p.ETag})
		}
		if !lp.IsTruncated || lp.Next <= marker {
			return out, nil
		}
		marker = lp.Next
	}
}

// findUpload returns the newest open upload of key, or "". It reads every page of the
// listing; the listing is by prefix, so uploads of other keys that start with key are skipped.
func (c *Client) findUpload(ctx context.Context, key string) (string, error) {
	id, when := "", ""
	keyMarker, idMarker := "", ""
	for {
		kv := []string{"uploads", "", "prefix", key}
		if keyMarker != "" {
			kv = append(kv, "key-marker", keyMarker)
		}
		if idMarker != "" {
			kv = append(kv, "upload-id-marker", idMarker)
		}
		st, b, err := c.call(ctx, "GET", "", query(kv...), nil, nil)
		if err != nil {
			return "", err
		}
		if st/100 != 2 {
			return "", refused("ListMultipartUploads", key, st, b)
		}
		var r struct {
			Uploads []struct {
				Key       string `xml:"Key"`
				UploadID  string `xml:"UploadId"`
				Initiated string `xml:"Initiated"`
			} `xml:"Upload"`
			IsTruncated    bool   `xml:"IsTruncated"`
			NextKeyMarker  string `xml:"NextKeyMarker"`
			NextUploadMark string `xml:"NextUploadIdMarker"`
		}
		if err := xml.Unmarshal(b, &r); err != nil {
			return "", fmt.Errorf("objstore: ListMultipartUploads %s: bad answer", key)
		}
		for _, u := range r.Uploads {
			if u.Key == key && u.Initiated >= when {
				id, when = u.UploadID, u.Initiated
			}
		}
		if !r.IsTruncated || (r.NextKeyMarker == keyMarker && r.NextUploadMark == idMarker) {
			return id, nil
		}
		keyMarker, idMarker = r.NextKeyMarker, r.NextUploadMark
	}
}

func (c *Client) createUpload(ctx context.Context, key string, o PutOptions) (string, error) {
	h := http.Header{}
	if o.ContentType != "" {
		h.Set("Content-Type", o.ContentType)
	}
	if o.CacheControl != "" {
		h.Set("Cache-Control", o.CacheControl)
	}
	st, b, err := c.call(ctx, "POST", key, query("uploads", ""), h, []byte{})
	if err != nil {
		return "", err
	}
	var r struct {
		UploadID string `xml:"UploadId"`
	}
	if st/100 != 2 || xml.Unmarshal(b, &r) != nil || r.UploadID == "" {
		return "", refused("CreateMultipartUpload", key, st, b)
	}
	return r.UploadID, nil
}

// Abort drops an upload and the parts it holds.
func (c *Client) Abort(ctx context.Context, key, uploadID string) error {
	st, b, err := c.call(ctx, "DELETE", key, query("uploadId", uploadID), nil, nil)
	if err != nil {
		return err
	}
	if st/100 != 2 && st != http.StatusNotFound {
		return refused("AbortMultipartUpload", key, st, b)
	}
	return nil
}

// putMultipart uploads in parts of partSize(size). It finds an open upload of the key and
// skips the parts whose size and sha256 the server already holds, so a run that stopped is
// resumed by running it again. Every part is signed and sent with its own sha256, and the
// whole file is hashed on the way: if it is not sha256hex, or not size bytes, nothing is
// completed, so a file that changed after it was hashed is never stored. The upload is
// aborted when the data is wrong or the server refuses a request; after a failure in
// transit it is kept for the next run (a bucket lifecycle rule should expire old ones).
func (c *Client) putMultipart(ctx context.Context, key string, size int64, sha256hex string, open func() (io.ReadCloser, error), o PutOptions) (err error) {
	ps, err := c.partSize(size)
	if err != nil {
		return err
	}
	id, err := c.findUpload(ctx, key)
	if err != nil {
		return err
	}
	have := map[int]partInfo{}
	if id != "" {
		parts, err := c.ListParts(ctx, key, id)
		if err != nil {
			return err
		}
		for _, p := range parts {
			have[p.Number] = p
		}
	} else if id, err = c.createUpload(ctx, key, o); err != nil {
		return err
	}
	defer func() {
		var he *Error
		if err != nil && (errors.Is(err, errBadData) || errors.As(err, &he) && he.Status/100 == 4) {
			// The upload id is useless or the data is wrong: drop it, on a context that survives a cancel.
			_ = c.Abort(context.WithoutCancel(ctx), key, id)
		}
	}()
	rc, err := open()
	if err != nil {
		return err
	}
	defer func() { _ = rc.Close() }()
	whole := sha256.New()
	// Read at most size+1 bytes: a file that grew after it was hashed stops at the first
	// byte over, before that byte is sent.
	src := io.LimitReader(rc, size+1)
	buf := make([]byte, ps)
	var done []partInfo
	var read int64
	for n := 1; ; n++ {
		m, rerr := io.ReadFull(src, buf)
		if rerr == io.EOF {
			break
		}
		if rerr != nil && rerr != io.ErrUnexpectedEOF {
			return rerr
		}
		chunk := buf[:m]
		read += int64(m)
		if read > size {
			return fmt.Errorf("%w: %s has more than the %d bytes signed", errBadData, key, size)
		}
		whole.Write(chunk)
		if p, ok := have[n]; ok && p.Size == int64(m) && sameETag(p.ETag, chunk) {
			done = append(done, partInfo{n, int64(m), p.ETag})
			continue
		}
		etag, err := c.uploadPart(ctx, key, id, n, chunk)
		if err != nil {
			return err
		}
		done = append(done, partInfo{n, int64(m), etag})
		if rerr != nil {
			break
		}
	}
	if read != size || hex.EncodeToString(whole.Sum(nil)) != sha256hex {
		return fmt.Errorf("%w: %s is %d bytes with a different sha256 than the one signed", errBadData, key, read)
	}
	return c.complete(ctx, key, id, done, o)
}

var errBadData = errors.New("objstore: the file changed after it was hashed")

// partMD5 is the md5 of a part: its S3 ETag (hex, in quotes) and its Content-MD5 (base64).
func partMD5(chunk []byte) [md5.Size]byte {
	return md5.Sum(chunk) //nolint:gosec // the S3 part ETag and Content-MD5 are md5, not a security hash
}

// sameETag reports whether a listed ETag is the md5 of chunk. A server whose ETag is
// something else (encrypted parts) never matches, so resume sends the part again: safe.
func sameETag(etag string, chunk []byte) bool {
	m := partMD5(chunk)
	return strings.Trim(etag, `"`) == hex.EncodeToString(m[:])
}

// uploadPart sends one part. Integrity of the part on the wire: the request is signed with
// the part's sha256 (X-Amz-Content-Sha256, which the server checks against the body) and
// carries Content-MD5, which the server checks too. R2 refuses x-amz-checksum-sha256 with
// 501 NotImplemented (2026-12-08), so no per-part checksum header is sent.
func (c *Client) uploadPart(ctx context.Context, key, id string, n int, chunk []byte) (string, error) {
	m := partMD5(chunk)
	return c.sendPart(ctx, key, id, n, chunk, base64.StdEncoding.EncodeToString(m[:]))
}

func (c *Client) sendPart(ctx context.Context, key, id string, n int, chunk []byte, contentMD5 string) (string, error) {
	sum := sha256.Sum256(chunk)
	h := http.Header{}
	if contentMD5 != "" {
		h.Set("Content-Md5", contentMD5)
	}
	q := query("partNumber", strconv.Itoa(n), "uploadId", id)
	open := func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(chunk)), nil }
	resp, err := c.do(ctx, "PUT", key+querySep+q, h, hex.EncodeToString(sum[:]), open, int64(len(chunk)))
	if err != nil {
		return "", cleanErr(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return "", refused("UploadPart", key, resp.StatusCode, b)
	}
	return resp.Header.Get("ETag"), nil
}

type completePart struct {
	PartNumber int    `xml:"PartNumber"`
	ETag       string `xml:"ETag"`
}

func (c *Client) complete(ctx context.Context, key, id string, parts []partInfo, o PutOptions) error {
	var body struct {
		XMLName xml.Name       `xml:"CompleteMultipartUpload"`
		Parts   []completePart `xml:"Part"`
	}
	for _, p := range parts {
		body.Parts = append(body.Parts, completePart{p.Number, p.ETag})
	}
	payload, err := xml.Marshal(body)
	if err != nil {
		return err
	}
	h := http.Header{}
	h.Set("Content-Type", "application/xml")
	if o.IfAbsent {
		h.Set("If-None-Match", "*")
	}
	st, b, err := c.call(ctx, "POST", key, query("uploadId", id), h, payload)
	if err != nil {
		return err
	}
	switch {
	case st == http.StatusPreconditionFailed && o.IfAbsent:
		_ = c.Abort(context.WithoutCancel(ctx), key, id)
		return ErrExists
	case st/100 != 2:
		return refused("CompleteMultipartUpload", key, st, b)
	case bytes.Contains(b, []byte("<Error>")):
		// S3 may answer 200 and put the error in the body. A server-side failure (the codes
		// below) counts as a 5xx, so the upload is kept for the next run; any other code is
		// a refusal and the upload is aborted.
		st := http.StatusBadRequest
		var e struct {
			Code string `xml:"Code"`
		}
		_ = xml.Unmarshal(b, &e)
		switch e.Code {
		case "InternalError", "ServiceUnavailable", "SlowDown":
			st = http.StatusServiceUnavailable
		}
		return refused("CompleteMultipartUpload", key, st, b)
	}
	return nil
}

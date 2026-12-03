package objstore

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
)

// ProbeResult is one answer of Probe: the question, "yes", "no" or "unknown", and a short
// detail (statuses and codes only, never a header or a credential).
type ProbeResult struct {
	Question string
	Answer   string
	Detail   string
}

// String is the one line Probe's callers print.
func (r ProbeResult) String() string {
	if r.Detail == "" {
		return r.Question + ": " + r.Answer
	}
	return r.Question + ": " + r.Answer + " (" + r.Detail + ")"
}

// Questions Probe answers (issue #551). They are the lines a run prints.
const (
	QuestionListChecksum = "ListParts returns ChecksumSHA256"
	QuestionIfNoneMatch  = "CompleteMultipartUpload honours If-None-Match: *"
	QuestionCompleteFail = "a failed Complete answers with a refusal the client maps"
	QuestionCleanup      = "probe objects removed"
)

// probeSize is the part size and the size of the first part: the 5 MiB minimum, so the
// probe sends about 20 MiB in all (5 MiB for the list test, 5 MiB for the failed Complete, two objects of 5 MiB + 1 KiB).
const probeSize = MinPartSize

// ProbeKeyPrefix starts the key every Probe object gets, after the caller's prefix. The rule
// "expire-bundle-probe-objects" in scripts/r2-lifecycle.json expires "objects/"+ProbeKeyPrefix
// (a test keeps them equal), because the temporary credentials cannot delete what Probe leaves.
const ProbeKeyPrefix = "probe-"

// Probe asks a real bucket the three open questions of the multipart upload (issue #551),
// with a small object under prefix + "probe-<random>/". It aborts the uploads it opened and
// tries to delete what it stored; temporary publish credentials have no delete right, so
// then it says which key is left (the cleanup answer). It never returns a credential. The
// prefix must be one the client's credentials reach (for example "objects/").
//
// A 200 answer to Complete that carries an <Error> cannot be provoked on demand, so
// QuestionCompleteFail forces the nearest failure (a part list with a wrong ETag) and
// reports the status and code the client saw; the mapping of an error inside a 200 is
// proven against the fake (objstoretest.Fake.FailComplete) and stays unobserved live until
// R2 sends one.
func Probe(ctx context.Context, c *Client, prefix string) []ProbeResult {
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	base := prefix + ProbeKeyPrefix + hex.EncodeToString(rnd[:]) + "/"
	pc := *c
	pc.PartSize, pc.MultipartThreshold = probeSize, probeSize/2
	var stored []string // keys that may exist after the run

	res := []ProbeResult{probeListChecksum(ctx, &pc, base+"list")}
	ifNone, key := probeIfNoneMatch(ctx, &pc, base+"exists")
	res = append(res, ifNone)
	if key != "" {
		stored = append(stored, key)
	}
	fail, key := probeCompleteFail(ctx, &pc, base+"fail")
	res = append(res, fail)
	if key != "" {
		stored = append(stored, key)
	}
	return append(res, probeCleanup(ctx, &pc, stored))
}

func probeData(n int) (b []byte, hexSum string, b64 string) {
	b = make([]byte, n)
	_, _ = rand.Read(b)
	s := sha256.Sum256(b)
	return b, hex.EncodeToString(s[:]), base64.StdEncoding.EncodeToString(s[:])
}

func unknown(q string, err error) ProbeResult {
	return ProbeResult{q, "unknown", errText(err)}
}

// errText is an error as a statuses-and-codes line: an *Error's status and body start.
func errText(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return fmt.Sprintf("%s: status %d %s", e.Op, e.Status, strings.Join(strings.Fields(e.Body), " "))
	}
	return err.Error()
}

// openPart uploads one part-sized part to a fresh upload of key; the upload is left open.
func openPart(ctx context.Context, c *Client, key string) (id string, sum string, etag string, err error) {
	b, _, b64 := probeData(probeSize)
	if id, err = c.createUpload(ctx, key, PutOptions{}); err != nil {
		return "", "", "", err
	}
	s := sha256.Sum256(b)
	if etag, err = c.uploadPart(ctx, key, id, 1, b, s[:], b64); err != nil {
		_ = c.Abort(context.WithoutCancel(ctx), key, id)
		return "", "", "", err
	}
	return id, b64, etag, nil
}

func probeListChecksum(ctx context.Context, c *Client, key string) ProbeResult {
	id, b64, _, err := openPart(ctx, c, key)
	if err != nil {
		return unknown(QuestionListChecksum, err)
	}
	defer func() { _ = c.Abort(context.WithoutCancel(ctx), key, id) }()
	parts, err := c.ListParts(ctx, key, id)
	switch {
	case err != nil:
		return unknown(QuestionListChecksum, err)
	case len(parts) != 1:
		return ProbeResult{QuestionListChecksum, "unknown", fmt.Sprintf("ListParts returned %d parts, want 1", len(parts))}
	case parts[0].Checksum == b64:
		return ProbeResult{QuestionListChecksum, "yes", "resume can skip parts it already holds"}
	case parts[0].Checksum == "":
		return ProbeResult{QuestionListChecksum, "no", "resume would resend every part (safe, slower)"}
	}
	return ProbeResult{QuestionListChecksum, "no", "ChecksumSHA256 present but not the one sent"}
}

// probeIfNoneMatch stores an object by multipart, then stores another under the same key
// with IfAbsent; a server that honours the header answers 412 (ErrExists) and keeps the first.
func probeIfNoneMatch(ctx context.Context, c *Client, key string) (ProbeResult, string) {
	put := func(b []byte, sum string) error {
		return c.Put(ctx, key, int64(len(b)), sum, func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(b)), nil
		}, PutOptions{IfAbsent: true})
	}
	first, sum1, _ := probeData(probeSize + 1024)
	if err := put(first, sum1); err != nil {
		return unknown(QuestionIfNoneMatch, err), ""
	}
	second, sum2, _ := probeData(probeSize + 2048)
	err := put(second, sum2)
	_, size, herr := c.Head(ctx, key)
	switch {
	case errors.Is(err, ErrExists) && herr == nil && size == int64(len(first)):
		return ProbeResult{QuestionIfNoneMatch, "yes", "412 on the second Complete, the first object kept"}, key
	case err == nil:
		return ProbeResult{QuestionIfNoneMatch, "no", "the second Complete overwrote the object: an IfAbsent publish of a large object is not safe"}, key
	}
	return unknown(QuestionIfNoneMatch, err), key
}

// probeCompleteFail forces a failed Complete (a wrong ETag for part 1) and reports what the
// client received. The client maps a refusal (4xx) to an error that aborts the upload.
func probeCompleteFail(ctx context.Context, c *Client, key string) (ProbeResult, string) {
	id, b64, _, err := openPart(ctx, c, key)
	if err != nil {
		return unknown(QuestionCompleteFail, err), ""
	}
	defer func() { _ = c.Abort(context.WithoutCancel(ctx), key, id) }()
	err = c.complete(ctx, key, id, []partInfo{{Number: 1, ETag: `"00000000000000000000000000000000"`, Checksum: b64}}, PutOptions{})
	var e *Error
	switch {
	case err == nil:
		return ProbeResult{QuestionCompleteFail, "no", "Complete accepted a wrong ETag and stored the object"}, key
	case errors.As(err, &e) && e.Status/100 == 4:
		return ProbeResult{QuestionCompleteFail, "yes", errText(err) + "; an error inside a 200 was not provoked"}, ""
	}
	return ProbeResult{QuestionCompleteFail, "unknown", errText(err)}, ""
}

// probeCleanup deletes the stored keys. A refused delete (temporary publish credentials have
// none) leaves them, and the answer names the keys so the owner or a lifecycle rule can.
func probeCleanup(ctx context.Context, c *Client, keys []string) ProbeResult {
	var left []string
	for _, k := range keys {
		if err := c.Delete(ctx, k); err != nil {
			left = append(left, k)
		}
	}
	if len(left) > 0 {
		return ProbeResult{QuestionCleanup, "no", "left for a lifecycle rule or the owner: " + strings.Join(left, ", ")}
	}
	return ProbeResult{QuestionCleanup, "yes", ""}
}

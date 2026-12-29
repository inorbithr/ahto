package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	artifactv1 "github.com/inorbithr/ahto/sdk/go/ahto/artifact/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// blobBytes is n deterministic bytes and their sha256.
func blobBytes(n int) ([]byte, string) {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*7 + i>>8)
	}
	h := sha256.Sum256(b)
	return b, hex.EncodeToString(h[:])
}

// blobFiles lists the blobs the store holds, as paths.
func blobFiles(t testing.TB, f *artFix) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(filepath.Join(filepath.Dir(f.path), "artifacts", "cas"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func (f *artFix) put(sha, media string, total, offset int64, data []byte) (BlobPut, error) {
	f.t.Helper()
	return f.st.PutBlob(f.t.Context(), f.project, sha, media, total, offset, data)
}

// A blob goes in by its hash and comes back whole and by range; the media type is the one
// the upload gave, and the same bytes again keep one file.
func TestBlobRoundTripAndRange(t *testing.T) {
	t.Parallel()
	f := newArtFix(t, Options{})
	b, sum := blobBytes(300 << 10)
	p, err := f.put(sum, "image/png", int64(len(b)), 0, b)
	if err != nil || !p.Complete || p.Received != int64(len(b)) {
		t.Fatalf("put = %+v, %v", p, err)
	}
	if _, err := f.put(sum, "image/png", int64(len(b)), 0, b); err != nil || len(blobFiles(t, f)) != 1 {
		t.Fatalf("the same bytes again: %v, %d files", err, len(blobFiles(t, f)))
	}
	var all []byte
	for off := int64(0); off < int64(len(b)); {
		r, err := f.st.GetBlob(t.Context(), sum, off, 100<<10, true)
		if err != nil {
			t.Fatal(err)
		}
		if r.MediaType != "image/png" || r.Bytes != int64(len(b)) || r.Offset != off {
			t.Fatalf("read = %+v", r)
		}
		all = append(all, r.Data...)
		off += int64(len(r.Data))
	}
	if !bytes.Equal(all, b) {
		t.Fatal("the ranges do not add up to the blob")
	}
	r, err := f.st.GetBlob(t.Context(), sum, 1000, 10, true)
	if err != nil || !bytes.Equal(r.Data, b[1000:1010]) {
		t.Fatalf("a range = %v, %v", r, err)
	}
	if r, _ := f.st.GetBlob(t.Context(), sum, int64(len(b))-5, 0, true); len(r.Data) != 5 {
		t.Fatalf("a read near the end answers %d bytes", len(r.Data))
	}
	if r, _ := f.st.GetBlob(t.Context(), sum, 0, 0, true); len(r.Data) != DefaultBlobRead {
		t.Fatalf("the default length is %d", len(r.Data))
	}
	_, err = f.st.GetBlob(t.Context(), sum, int64(len(b)), 1, true)
	refusedWith(t, err, CodeBadRange)
	_, other := blobBytes(10)
	if _, err := f.st.GetBlob(t.Context(), other, 0, 1, true); status.Code(err) != codes.NotFound {
		t.Fatalf("an unknown blob: %v", err)
	}
}

// A blob of several chunks is staged, resumed and hashed whole before it is named.
func TestBlobChunkedUpload(t *testing.T) {
	t.Parallel()
	f := newArtFix(t, Options{})
	b, sum := blobBytes(5 << 20)
	c := int64(MaxBlobChunk)
	p, err := f.put(sum, "video/mp4", int64(len(b)), 0, b[:c])
	if err != nil || p.Complete || p.Received != c {
		t.Fatalf("first chunk = %+v, %v", p, err)
	}
	if _, err := f.st.GetBlob(t.Context(), sum, 0, 1, true); status.Code(err) != codes.NotFound {
		t.Fatalf("half an upload is readable: %v", err)
	}
	if p, err := f.put(sum, "video/mp4", int64(len(b)), 0, b[:c]); err != nil || p.Received != c {
		t.Fatalf("the first chunk again = %+v, %v", p, err)
	}
	_, err = f.put(sum, "video/mp4", int64(len(b)), 3*c, b[c:2*c])
	refusedWith(t, err, CodeBadChunk)
	if p, err = f.put(sum, "video/mp4", int64(len(b)), c, b[c:2*c]); err != nil || p.Received != 2*c {
		t.Fatalf("second chunk = %+v, %v", p, err)
	}
	if p, err = f.put(sum, "video/mp4", int64(len(b)), 2*c, b[2*c:]); err != nil || !p.Complete {
		t.Fatalf("last chunk = %+v, %v", p, err)
	}
	r, err := f.st.GetBlob(t.Context(), sum, 4<<20, 1<<20, true)
	if err != nil || !bytes.Equal(r.Data, b[4<<20:5<<20]) || r.MediaType != "video/mp4" {
		t.Fatalf("read = %v, %v", r, err)
	}
	if left, _ := os.ReadDir(f.st.blobs.upload); len(left) != 0 {
		t.Fatalf("staging left %d files", len(left))
	}
}

// The hash of a blob another project holds is no proof of its bytes: a chunked upload of it is
// complete for this project only once this project sent bytes that hash to it.
func TestBlobHeldHashNeedsItsBytes(t *testing.T) {
	t.Parallel()
	f := newArtFix(t, Options{})
	b, sum := blobBytes(3 << 20)
	total, c := int64(len(b)), int64(MaxBlobChunk)
	other := add(t, f.st, "", "second project").GetId()
	send := func(project string, data []byte) (p BlobPut, err error) {
		for at := int64(0); at < total && err == nil && !p.Complete; at += c {
			p, err = f.st.PutBlob(t.Context(), project, sum, "image/png", total, at, data[at:min(at+c, total)])
		}
		return p, err
	}
	holders := func() int {
		t.Helper()
		h, err := f.st.blobHolders(sum)
		if err != nil {
			t.Fatal(err)
		}
		return len(h)
	}
	if p, err := send(f.project, b); err != nil || !p.Complete {
		t.Fatalf("the first upload = %+v, %v", p, err)
	}
	if p, err := f.st.PutBlob(t.Context(), other, sum, "image/png", total, 0, b[:c]); err != nil || p.Complete || p.Received != c {
		t.Fatalf("one chunk of a held blob = %+v, %v", p, err)
	}
	if p, err := send(other, make([]byte, total)); err == nil || p.Complete {
		t.Fatalf("other bytes under a held hash = %+v, %v", p, err)
	}
	if n := holders(); n != 1 {
		t.Fatalf("%d projects hold the blob, want 1", n)
	}
	if p, err := send(other, b); err != nil || !p.Complete {
		t.Fatalf("the bytes = %+v, %v", p, err)
	}
	if n, files := holders(), len(blobFiles(t, f)); n != 2 || files != 1 {
		t.Fatalf("%d projects hold the blob in %d files, want 2 in 1", n, files)
	}
	if p, err := f.st.PutBlob(t.Context(), other, sum, "image/png", total, 0, b[:c]); err != nil || !p.Complete {
		t.Fatalf("sent again by a project that sent it = %+v, %v", p, err)
	}
}

// A bad hash, a bad size, a bad type and a full project are refused with their codes and keep
// nothing: no file, no name, no staging.
func TestBlobRefusals(t *testing.T) {
	t.Parallel()
	f := newArtFix(t, Options{Artifacts: ArtifactLimits{Blob: 50, Project: 100}})
	b, sum := blobBytes(40)
	_, wrong := blobBytes(41)
	for _, tc := range []struct {
		name, sha, media string
		total, off       int64
		data             []byte
		code             string
	}{
		{"malformed hash", "XYZ", "image/png", 40, 0, b, CodeBadHash},
		{"bytes that do not hash to it", wrong, "image/png", 40, 0, b, CodeBadHash},
		{"svg", sum, "image/svg+xml", 40, 0, b, CodeBadMediaType},
		{"over the blob limit", sum, "image/png", 51, 0, b, CodeTooLarge},
		{"no size", sum, "image/png", 0, 0, b, CodeTooLarge},
		{"a chunk past the end", sum, "image/png", 40, 10, b, CodeBadChunk},
		{"no bytes", sum, "image/png", 40, 0, nil, CodeBadChunk},
	} {
		if _, err := f.put(tc.sha, tc.media, tc.total, tc.off, tc.data); err == nil {
			t.Errorf("%s: no refusal", tc.name)
		} else {
			refusedWith(t, err, tc.code)
		}
	}
	if st := status.Code(func() error { _, err := f.put(sum, "image/png", 51, 0, b); return err }()); st != codes.ResourceExhausted {
		t.Errorf("too_large is %v, want ResourceExhausted", st)
	}
	if n := len(blobFiles(t, f)); n != 0 {
		t.Fatalf("refusals left %d blob files", n)
	}
	if _, err := f.st.PutBlob(t.Context(), "nope", sum, "image/png", 40, 0, b); err == nil {
		t.Error("a blob for no project")
	}
	// A project holds 100 bytes: 40 and 50 fit, another 50 does not, and the same blob twice counts once.
	b2, s2 := blobBytes(50)
	b3, s3 := blobBytes(45)
	for _, p := range []struct {
		sum string
		b   []byte
	}{{sum, b}, {s2, b2}, {sum, b}} {
		if _, err := f.put(p.sum, "image/png", int64(len(p.b)), 0, p.b); err != nil {
			t.Fatal(err)
		}
	}
	_, err := f.put(s3, "image/png", int64(len(b3)), 0, b3)
	refusedWith(t, err, CodeProjectFull)
	if st := status.Code(err); st != codes.ResourceExhausted {
		t.Errorf("project_full is %v", st)
	}
	// A blob a version names counts too, once.
	id := f.create("image", false)
	f.version(id, &ArtifactBody{Blob: &BlobRef{SHA256: sum, Bytes: 40, MediaType: "image/png"}})
	if _, err := f.put(sum, "image/png", 40, 0, b); err != nil {
		t.Fatalf("a blob already named: %v", err)
	}
}

// The 32 MiB and 1 GiB defaults are the owner's, 2026-12-20.
func TestBlobDefaultLimits(t *testing.T) {
	t.Parallel()
	f := newArtFix(t, Options{})
	_, sum := blobBytes(10)
	_, err := f.put(sum, "image/png", 32<<20+1, 0, make([]byte, 10))
	refusedWith(t, err, CodeTooLarge)
	for i := range 32 { // 32 blobs of 32 MiB declared: a stored row each, no bytes needed
		if _, err := f.st.db.ExecContext(t.Context(), `INSERT INTO artifact_blob_files VALUES (?, ?, ?, 'image/png', now(), NULL)`, f.project, sha(string(rune('a'+i))), int64(32<<20)); err != nil {
			t.Fatal(err)
		}
	}
	_, err = f.put(sum, "image/png", 1, 0, []byte{1})
	refusedWith(t, err, CodeProjectFull)
}

// The sweep keeps a blob a live version names and drops the others after the grace period; a
// removed artifact's blob is dropped after the grace counted from the sweep that saw it idle.
func TestBlobSweep(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	f := newArtFix(t, Options{Now: func() time.Time { return now }})
	named, sumNamed := blobBytes(2000)
	loose, sumLoose := blobBytes(3000)
	for _, p := range []struct {
		sum string
		b   []byte
	}{{sumNamed, named}, {sumLoose, loose}} {
		if _, err := f.put(p.sum, "image/png", int64(len(p.b)), 0, p.b); err != nil {
			t.Fatal(err)
		}
	}
	id := f.create("image", false)
	f.version(id, &ArtifactBody{Blob: &BlobRef{SHA256: sumNamed, Bytes: 2000, MediaType: "image/png"}})
	sweep := func(after time.Duration) int {
		t.Helper()
		now = now.Add(after)
		n, err := f.st.SweepBlobs(t.Context(), BlobGrace)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	readable := func(sum string) bool { _, err := f.st.GetBlob(t.Context(), sum, 0, 1, true); return err == nil }
	if n := sweep(0); n != 0 || !readable(sumNamed) || !readable(sumLoose) {
		t.Fatalf("a sweep on the day dropped %d", n)
	}
	if n := sweep(29 * 24 * time.Hour); n != 0 || !readable(sumLoose) {
		t.Fatalf("inside the grace period: dropped %d", n)
	}
	if n := sweep(2 * 24 * time.Hour); n != 1 || readable(sumLoose) || !readable(sumNamed) {
		t.Fatalf("after the grace period: dropped %d, loose %v, named %v", n, readable(sumLoose), readable(sumNamed))
	}
	if files := blobFiles(t, f); len(files) != 1 {
		t.Fatalf("%d files held, want the named one", len(files))
	}
	// The artifact goes: the blob goes idle at the next sweep and is dropped a grace period later.
	f.write(id, kindRemove, nil)
	if n := sweep(time.Hour); n != 0 || !readable(sumNamed) {
		t.Fatalf("a removed artifact's blob went at once (%d)", n)
	}
	if n := sweep(BlobGrace + time.Hour); n != 1 || len(blobFiles(t, f)) != 0 {
		t.Fatalf("a removed artifact's blob stayed (%d, %d files)", n, len(blobFiles(t, f)))
	}
	// An upload no version used is not found once dropped, and its row is gone.
	var rows int
	if err := f.st.db.QueryRowContext(t.Context(), `SELECT count(*) FROM artifact_blob_files`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("%d rows left: %v", rows, err)
	}
}

// Two projects holding one blob: the file stays until neither holds it. An old half upload is removed.
func TestBlobSweepSharedAndStaging(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	f := newArtFix(t, Options{Now: func() time.Time { return now }})
	other := add(t, f.st, "", "second project").GetId()
	b, sum := blobBytes(100)
	if _, err := f.put(sum, "image/png", 100, 0, b); err != nil {
		t.Fatal(err)
	}
	now = now.Add(20 * 24 * time.Hour)
	if _, err := f.st.PutBlob(t.Context(), other, sum, "image/png", 100, 0, b); err != nil {
		t.Fatal(err)
	}
	if _, err := f.put(sum, "image/png", 100, 0, b); err != nil { // the first project uploads it again
		t.Fatal(err)
	}
	big, bigSum := blobBytes(3 << 20)
	if _, err := f.put(bigSum, "image/png", int64(len(big)), 0, big[:MaxBlobChunk]); err != nil {
		t.Fatal(err)
	}
	now = now.Add(11 * 24 * time.Hour) // the first rows are 11 days old again, the second project's 11: none is past the grace period
	if n, err := f.st.SweepBlobs(t.Context(), BlobGrace); err != nil || n != 0 {
		t.Fatalf("dropped %d, %v", n, err)
	}
	if left, _ := os.ReadDir(f.st.blobs.upload); len(left) != 0 {
		t.Fatalf("a half upload a day old is left: %d", len(left))
	}
	now = now.Add(BlobGrace)
	if n, err := f.st.SweepBlobs(t.Context(), BlobGrace); err != nil || n != 1 {
		t.Fatalf("dropped %d, %v", n, err)
	}
}

// A blob the store holds with no upload and no version naming it is not served.
func TestBlobUnnamedFileIsNotServed(t *testing.T) {
	t.Parallel()
	f := newArtFix(t, Options{})
	b, sum := blobBytes(64)
	if _, _, err := f.st.blobs.cas.Put(t.Context(), bytes.NewReader(b)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.GetBlob(t.Context(), sum, 0, 0, true); status.Code(err) != codes.NotFound {
		t.Fatalf("an unnamed blob: %v", err)
	}
}

// The signed media type wins over the uploaded one, and the stored blob keeps json as a picture's blob.
func TestBlobSignedMediaTypeWins(t *testing.T) {
	t.Parallel()
	f := newArtFix(t, Options{})
	b, sum := blobBytes(64)
	if _, err := f.put(sum, "application/json", 64, 0, b); err != nil {
		t.Fatal(err)
	}
	id := f.create("image", false)
	f.version(id, &ArtifactBody{Blob: &BlobRef{SHA256: sum, Bytes: 64, MediaType: "image/webp"}})
	r, err := f.st.GetBlob(t.Context(), sum, 0, 0, true)
	if err != nil || r.MediaType != "image/webp" {
		t.Fatalf("read = %+v, %v", r, err)
	}
}

// BenchmarkBlobPut is the blob write: one 1 MiB blob per op, hashed and renamed into place.
func BenchmarkBlobPut(b *testing.B) {
	f := newArtFix(b, Options{Artifacts: ArtifactLimits{Project: 1 << 40}})
	data := make([]byte, 1<<20)
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	var n int
	for b.Loop() {
		n++
		data[0], data[1], data[2], data[3] = byte(n), byte(n>>8), byte(n>>16), byte(n>>24) // a new hash each time
		h := sha256.Sum256(data)
		if _, err := f.st.PutBlob(b.Context(), f.project, hex.EncodeToString(h[:]), "image/png", int64(len(data)), 0, data); err != nil {
			b.Fatal(err)
		}
	}
}

// A holder whose repositories cannot be read keeps the blob back.
func TestBlobBarredUnreadableHolder(t *testing.T) {
	t.Parallel()
	f := newArtFix(t, Options{})
	b, sum := blobBytes(64)
	if _, err := f.st.PutBlob(t.Context(), f.project, sum, "image/png", int64(len(b)), 0, b); err != nil {
		t.Fatal(err)
	}
	s, open := NewServer(f.st, nil), func(string) bool { return false }
	if s.BlobBarred(sum, true, open) {
		t.Fatal("control: an open project's blob is barred")
	}
	if _, err := f.st.db.ExecContext(t.Context(), "ALTER TABLE tasks RENAME COLUMN repository_id TO gone"); err != nil {
		t.Fatal(err)
	}
	if !s.BlobBarred(sum, true, open) {
		t.Error("a blob is open though its project cannot be read")
	}
}

// BenchmarkBlobBarred is the store's answer to who holds a blob, asked on each read of a picture
// while a never_share list is set: with a few ops in the lake and with 200,000 more.
func BenchmarkBlobBarred(b *testing.B) {
	f := newArtFix(b, Options{})
	data, sum := blobBytes(64)
	if _, err := f.st.PutBlob(b.Context(), f.project, sum, "image/png", int64(len(data)), 0, data); err != nil {
		b.Fatal(err)
	}
	s := NewServer(f.st, nil)
	a, err := s.Artifacts().CreateArtifact(b.Context(), &artifactv1.CreateArtifactRequest{Project: f.project, Title: "a", Kind: "image"})
	if err != nil {
		b.Fatal(err)
	}
	if _, err := s.Artifacts().AddVersion(b.Context(), &artifactv1.AddVersionRequest{Id: a.GetArtifact().GetId(),
		Body: &artifactv1.AddVersionRequest_Blob{Blob: &artifactv1.BlobRef{Sha256: sum, Bytes: int64(len(data)), MediaType: "image/png"}}}); err != nil {
		b.Fatal(err)
	}
	open := func(string) bool { return false }
	for _, more := range []int{0, 200000} {
		if _, err := f.st.db.ExecContext(b.Context(), `INSERT INTO task_ops (op_id, peer_id, seq, hlc, task_id, kind, body, sig)
			SELECT 'bench' || i, 'bench', i, i, 'bench', 'set_state', ''::BLOB, ''::BLOB FROM range(?) t(i)`, more); err != nil {
			b.Fatal(err)
		}
		for _, private := range []bool{true, false} {
			b.Run(fmt.Sprintf("ops=%d/private=%v", more, private), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					s.BlobBarred(sum, private, open)
				}
			})
		}
	}
}

// BenchmarkBlobRangeRead is the range read: 256 KiB at a moving offset of a 32 MiB blob.
func BenchmarkBlobRangeRead(b *testing.B) {
	f := newArtFix(b, Options{})
	big, sum := blobBytes(32 << 20)
	for off := 0; off < len(big); off += MaxBlobChunk {
		if _, err := f.st.PutBlob(b.Context(), f.project, sum, "video/mp4", int64(len(big)), int64(off), big[off:min(off+MaxBlobChunk, len(big))]); err != nil {
			b.Fatal(err)
		}
	}
	b.SetBytes(DefaultBlobRead)
	b.ReportAllocs()
	var off int64
	for b.Loop() {
		r, err := f.st.GetBlob(b.Context(), sum, off, DefaultBlobRead, true)
		if err != nil || len(r.Data) != DefaultBlobRead {
			b.Fatal(err)
		}
		off = (off + DefaultBlobRead) % (32<<20 - DefaultBlobRead)
	}
}

// A blob that was idle past the grace period and is uploaded again while the sweep is between
// its check and its remove keeps its file: the sweep holds the hash's lock there.
func TestBlobSweepRaceWithUpload(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	f := newArtFix(t, Options{Now: func() time.Time { return now }})
	b, sum := blobBytes(500)
	if _, err := f.put(sum, "image/png", 500, 0, b); err != nil {
		t.Fatal(err)
	}
	now = now.Add(BlobGrace + time.Hour)
	done := make(chan error, 1)
	f.st.afterBlobCheck = func() { // the upload starts now, while the sweep holds the lock
		go func() { _, err := f.put(sum, "image/png", 500, 0, b); done <- err }()
		time.Sleep(100 * time.Millisecond) // long enough for the upload to reach the lock
	}
	if _, err := f.st.SweepBlobs(t.Context(), BlobGrace); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	r, err := f.st.GetBlob(t.Context(), sum, 0, 0, true)
	if err != nil || !bytes.Equal(r.Data, b) || len(blobFiles(t, f)) != 1 {
		t.Fatalf("the re-uploaded blob: %v, %d files", err, len(blobFiles(t, f)))
	}
}

// Half uploads count against the project's room: many open uploads cannot pass the cap.
func TestBlobStagedBytesCount(t *testing.T) {
	t.Parallel()
	f := newArtFix(t, Options{Artifacts: ArtifactLimits{Project: 5 << 20}})
	chunk := make([]byte, MaxBlobChunk)
	open := func(i int) error {
		_, err := f.put(sha(string(rune('A'+i))), "video/mp4", 2*MaxBlobChunk, 0, chunk)
		return err
	}
	// Each open upload holds 2 MiB staged and says it will be 4 MiB: the first fits (4 of 5),
	// the second would hold 2 staged + 4 more (6 of 5).
	if err := open(0); err != nil {
		t.Fatal(err)
	}
	refusedWith(t, open(1), CodeProjectFull)
	// Another project's staging is its own.
	other := add(t, f.st, "", "second").GetId()
	if _, err := f.st.PutBlob(t.Context(), other, sha("Z"), "video/mp4", 2*MaxBlobChunk, 0, chunk); err != nil {
		t.Fatalf("another project: %v", err)
	}
}

// BenchmarkBlobSmallRead is the read of a 1 KiB blob a shared version names: the full view,
// and a caller who may not see private artifacts (one more lookup on the hash index).
func BenchmarkBlobSmallRead(b *testing.B) {
	f := newArtFix(b, Options{})
	data, sum := blobBytes(1024)
	if _, err := f.put(sum, "image/png", 1024, 0, data); err != nil {
		b.Fatal(err)
	}
	f.version(f.create("image", false), &ArtifactBody{Blob: &BlobRef{SHA256: sum, Bytes: 1024, MediaType: "image/png"}})
	for _, private := range []bool{true, false} {
		b.Run(map[bool]string{true: "full", false: "limited"}[private], func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if r, err := f.st.GetBlob(b.Context(), sum, 0, 1024, private); err != nil || len(r.Data) != 1024 {
					b.Fatal(err)
				}
			}
		})
	}
}

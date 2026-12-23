package task

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	casstore "github.com/inorbithr/ahto/src/cas"
)

// Local blobs (atlas/rfc/0066, phase 4). A blob is a file named by the SHA-256 of its bytes
// in a casstore.Store (the one content-addressed store of the repo, held with no byte cap so it
// never evicts: a blob is state, not a cache). artifact_blob_files says which project each
// upload counts against and when it went idle. ahto never decodes, runs or renders a blob;
// the media type is the signed or the uploaded one, never sniffed.

// More refusal codes of the blob rpcs.
const (
	CodeBadHash  = "bad_hash"
	CodeBadChunk = "bad_chunk"
	CodeBadRange = "bad_range"
	CodeNoBlob   = "blob_not_found"
)

// Bounds of one blob call and of retention.
const (
	// MaxBlobChunk is the most bytes one PutBlob or GetBlob call carries: 2 MiB, so a base64
	// JSON body stays under the gateway's 4 MiB request limit.
	MaxBlobChunk = 2 << 20
	// DefaultBlobRead is the length of a GetBlob that names none.
	DefaultBlobRead = 256 << 10
	// BlobGrace is how long an unreferenced blob is kept: 30 days (RFC 0066, Retention).
	BlobGrace = 30 * 24 * time.Hour
	// staleUpload is how old a half-finished upload is when the sweep removes it.
	staleUpload = 24 * time.Hour
	lockShards  = 64
)

// blobStore is the files side of the blob store: the cas and the staging folder of chunked uploads.
type blobStore struct {
	cas    *casstore.Store
	upload string // <dir>/upload/<sha256>.part
	locks  [lockShards]sync.Mutex
}

func openBlobStore(dir string) (*blobStore, error) {
	c, err := casstore.Open(dir, casstore.Options{MaxBytes: math.MaxInt64})
	if err != nil {
		return nil, err
	}
	up := filepath.Join(dir, "upload")
	_ = os.RemoveAll(up) // an upload a restart cut is started again
	if err := os.MkdirAll(up, 0o750); err != nil {
		return nil, fmt.Errorf("blob store: %w", err)
	}
	return &blobStore{cas: c, upload: up}, nil
}

// stagePath is the staging file of project's upload of sha. The project is in the name so the
// room check can count what each project has staged.
func (b *blobStore) stagePath(project, sha string) string {
	h := sha256.Sum256([]byte(project))
	return filepath.Join(b.upload, sha+"-"+hex.EncodeToString(h[:8])+".part")
}

// staged is the bytes project holds in staging files other than sha's own.
func (b *blobStore) staged(project, sha string) int64 {
	suffix := b.stagePath(project, "")[len(b.upload)+1:] // "-<project hash>.part"
	ents, err := os.ReadDir(b.upload)
	if err != nil {
		return 0
	}
	var n int64
	for _, e := range ents {
		if name := e.Name(); strings.HasSuffix(name, suffix) && !strings.HasPrefix(name, sha) {
			if info, err := e.Info(); err == nil {
				n += info.Size()
			}
		}
	}
	return n
}

// lock serialises the uploads of one hash; the shard is its first hex digits.
func (b *blobStore) lock(sha string) func() {
	m := &b.locks[(hexVal(sha[0])<<4|hexVal(sha[1]))%lockShards]
	m.Lock()
	return m.Unlock
}

func hexVal(c byte) int {
	if c >= 'a' {
		return int(c-'a') + 10
	}
	return int(c - '0')
}

// BlobPut is where a PutBlob stands.
type BlobPut struct {
	SHA256   string
	Received int64
	Complete bool
}

// BlobRead is one range of a blob.
type BlobRead struct {
	SHA256, MediaType string
	Bytes, Offset     int64
	Data              []byte
}

// PutBlob stores one chunk of the blob sha for project. A blob that fits one chunk is hashed
// and renamed into place straight from data; a larger one is appended to a staging file and,
// once whole, hashed through the cas into place. The size, the media type and the project's
// room are checked before a byte is kept.
func (st *Store) PutBlob(ctx context.Context, project, sha, mediaType string, total, offset int64, data []byte) (BlobPut, error) {
	out := BlobPut{SHA256: sha}
	switch {
	case !sha256Hex.MatchString(sha):
		return out, refuse(CodeBadHash, "sha256 is not 64 lower-case hex digits")
	case !slices.Contains(blobTypes, mediaType):
		return out, refuse(CodeBadMediaType, "media_type %q is not on the allowlist", mediaType)
	case total < 1 || total > st.limits.Blob:
		return out, refuse(CodeTooLarge, "a blob is 1 to %d bytes, this one says %d", st.limits.Blob, total)
	case len(data) > MaxBlobChunk:
		return out, refuse(CodeBadChunk, "a chunk is at most %d bytes", MaxBlobChunk)
	case offset < 0 || offset+int64(len(data)) > total || len(data) == 0:
		return out, refuse(CodeBadChunk, "the chunk at %d of %d bytes does not fit a blob of %d", offset, len(data), total)
	}
	if err := st.checkBlobRoom(ctx, project, sha, total); err != nil {
		return out, err
	}
	defer st.blobs.lock(sha)()
	if offset == 0 && int64(len(data)) == total { // hashed before anything is kept, held already or not
		return st.finishBlob(ctx, out, project, mediaType, total, bytes.NewReader(data))
	}
	if sent, err := st.uploaded(ctx, project, sha); err != nil {
		return out, err
	} else if sent {
		out.Received, out.Complete = total, true
		return out, st.recordBlob(ctx, project, sha, mediaType, total)
	}
	return st.stageBlob(ctx, out, project, mediaType, total, offset, data)
}

// uploaded says whether project was sent the bytes of blob sha before and the store still has
// them. A blob only another project holds is not: its hash alone is no proof of the bytes, so
// they are staged and hashed again (and the store keeps the one file).
func (st *Store) uploaded(ctx context.Context, project, sha string) (bool, error) {
	var n int
	if err := st.db.QueryRowContext(ctx, `SELECT count(*) FROM artifact_blob_files WHERE project = ? AND sha256 = ?`, project, sha).Scan(&n); err != nil || n == 0 {
		return false, err
	}
	missing, err := st.blobs.cas.Has(ctx, []string{sha})
	return err == nil && len(missing) == 0, err
}

// stageBlob appends a chunk of a blob of several to its staging file and, when it is whole,
// stores it.
func (st *Store) stageBlob(ctx context.Context, out BlobPut, project, mediaType string, total, offset int64, data []byte) (BlobPut, error) {
	part := st.blobs.stagePath(project, out.SHA256)
	flags := os.O_WRONLY | os.O_CREATE | os.O_APPEND
	if offset == 0 {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(part, flags, 0o600)
	if err != nil {
		return out, err
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return out, err
	}
	have := fi.Size()
	switch {
	case offset+int64(len(data)) <= have: // a chunk sent again: say where the upload stands
		_ = f.Close()
		out.Received = have
		return out, nil
	case offset != have:
		_ = f.Close()
		return out, refuse(CodeBadChunk, "the next chunk starts at %d, this one at %d", have, offset)
	}
	_, werr := f.Write(data)
	if err := errors.Join(werr, f.Close()); err != nil {
		return out, err
	}
	out.Received = have + int64(len(data))
	if out.Received < total {
		return out, nil
	}
	r, err := os.Open(part)
	if err != nil {
		return out, err
	}
	defer func() { _ = r.Close(); _ = os.Remove(part) }()
	return st.finishBlob(ctx, out, project, mediaType, total, r)
}

// finishBlob hashes r into the store; a mismatch keeps nothing.
func (st *Store) finishBlob(ctx context.Context, out BlobPut, project, mediaType string, total int64, r io.Reader) (BlobPut, error) {
	if _, err := st.blobs.cas.PutVerified(ctx, out.SHA256, r); errors.Is(err, casstore.ErrMismatch) {
		return out, refuse(CodeBadHash, "the bytes do not hash to %s", out.SHA256)
	} else if err != nil {
		return out, err
	}
	out.Received, out.Complete = total, true
	return out, st.recordBlob(ctx, project, out.SHA256, mediaType, total)
}

// recordBlob notes that project holds blob sha, live again if it was idle.
func (st *Store) recordBlob(ctx context.Context, project, sha, mediaType string, total int64) error {
	_, err := st.db.ExecContext(ctx, `INSERT INTO artifact_blob_files (project, sha256, bytes, media_type, stored_at, idle_since) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (project, sha256) DO UPDATE SET stored_at = excluded.stored_at, idle_since = excluded.idle_since`,
		project, sha, total, mediaType, st.now(), st.now())
	return err
}

func (st *Store) now() time.Time {
	if st.clock.nowFunc != nil {
		return st.clock.nowFunc()
	}
	return time.Now()
}

// checkBlobRoom refuses a blob that would take the project past its byte limit. A blob the
// project already holds, as a stored upload or as a version's reference, is counted once.
func (st *Store) checkBlobRoom(ctx context.Context, project, sha string, total int64) error {
	var n int
	if err := st.db.QueryRowContext(ctx, `SELECT count(*) FROM tasks WHERE id = ? AND NOT deleted AND COALESCE(parent_id, '') = ''`, project).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return invalid("project %q is not a project (a root task)", project)
	}
	var used int64
	err := st.db.QueryRowContext(ctx, `SELECT COALESCE(sum(b), 0) FROM (
		SELECT sha256, max(bytes) AS b FROM (
			SELECT sha256, bytes FROM artifact_blobs WHERE project = ?
			UNION ALL SELECT sha256, bytes FROM artifact_blob_files WHERE project = ?) GROUP BY sha256) WHERE sha256 <> ?`, project, project, sha).Scan(&used)
	if err != nil {
		return err
	}
	used += st.blobs.staged(project, sha) // half uploads occupy the project's room too
	if used+total > st.limits.Project {
		return refuse(CodeProjectFull, "project %s would hold %d blob bytes, the most allowed is %d", project, used+total, st.limits.Project)
	}
	return nil
}

// GetBlob reads length bytes of blob sha from offset: the file is opened and read at the
// offset, so a range of a large blob costs the range, not the blob. The bytes were hashed
// when they were stored and are not hashed again. A blob no upload and no version names is
// not found, whatever the store holds. A caller who may not see private artifacts (private
// false, the rule of WatchArtifacts) gets a blob only when a network-chain version of a non-private artifact names it (an upload alone does not count).
func (st *Store) GetBlob(ctx context.Context, sha string, offset, length int64, private bool) (*BlobRead, error) {
	if !sha256Hex.MatchString(sha) {
		return nil, refuse(CodeBadHash, "sha256 is not 64 lower-case hex digits")
	}
	if length <= 0 {
		length = DefaultBlobRead
	}
	length = min(length, MaxBlobChunk)
	var mediaType string
	var total int64
	var err error
	if private {
		err = st.db.QueryRowContext(ctx, `SELECT media_type, bytes FROM (
			SELECT media_type, bytes, 0 AS o FROM artifact_blobs WHERE sha256 = ?
			UNION ALL SELECT media_type, bytes, 1 FROM artifact_blob_files WHERE sha256 = ?) ORDER BY o LIMIT 1`, sha, sha).Scan(&mediaType, &total)
	} else {
		// Only a blob a network-chain version of a non-private artifact names: an upload no
		// version names yet does not count. One query: a seek on the hash index, then two
		// primary keys.
		err = st.db.QueryRowContext(ctx, `SELECT b.media_type, b.bytes FROM artifact_blobs b JOIN artifacts a ON a.id = b.artifact_id JOIN task_ops o ON o.op_id = b.version_id
			WHERE b.sha256 = ? AND NOT a.private AND o.network <> '' LIMIT 1`, sha).Scan(&mediaType, &total)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFoundBlob(sha)
	}
	if err != nil {
		return nil, err
	}
	if offset < 0 || offset >= total {
		return nil, refuse(CodeBadRange, "offset %d is outside a blob of %d bytes", offset, total)
	}
	f, err := os.Open(st.blobs.cas.File(sha))
	if err != nil {
		return nil, notFoundBlob(sha)
	}
	defer func() { _ = f.Close() }()
	if fi, err := f.Stat(); err != nil || fi.Size() != total {
		return nil, notFoundBlob(sha)
	}
	buf := make([]byte, min(length, total-offset))
	if _, err := f.ReadAt(buf, offset); err != nil {
		return nil, err
	}
	return &BlobRead{SHA256: sha, MediaType: mediaType, Bytes: total, Offset: offset, Data: buf}, ctx.Err()
}

func notFoundBlob(sha string) error {
	return status.Errorf(codes.NotFound, "%s: no blob %s", CodeNoBlob, sha)
}

// SweepBlobs is the retention sweep. A stored blob is live while a version of an artifact that
// is not removed names it. The sweep marks one idle when it finds none (an upload no version
// has used, or one whose artifact was removed), clears the mark when a version names it
// again, and drops an idle one, with its file once no project holds it and no version names it,
// after grace. It also removes half-finished uploads older than a day. It reports how many
// blob files it deleted.
func (st *Store) SweepBlobs(ctx context.Context, grace time.Duration) (int, error) {
	st.mu.Lock() // a version that names a blob is written under this lock: no one names it between the check and the delete
	defer st.mu.Unlock()
	now := st.now()
	const live = `EXISTS (SELECT 1 FROM artifact_blobs b JOIN artifacts a ON a.id = b.artifact_id WHERE b.sha256 = f.sha256 AND NOT a.deleted)`
	if _, err := st.db.ExecContext(ctx, `UPDATE artifact_blob_files f SET idle_since = NULL WHERE `+live); err != nil {
		return 0, err
	}
	if _, err := st.db.ExecContext(ctx, `UPDATE artifact_blob_files f SET idle_since = ? WHERE idle_since IS NULL AND NOT `+live, now); err != nil {
		return 0, err
	}
	rows, err := st.db.QueryContext(ctx, `DELETE FROM artifact_blob_files WHERE idle_since < ? RETURNING sha256`, now.Add(-grace))
	if err != nil {
		return 0, err
	}
	var dropped []string
	for rows.Next() {
		var sha string
		if err := rows.Scan(&sha); err != nil {
			return 0, errors.Join(err, rows.Close())
		}
		dropped = append(dropped, sha)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, err
	}
	removed := 0
	for _, sha := range slices.Compact(slices.Sorted(slices.Values(dropped))) {
		gone, err := st.dropBlobFile(ctx, sha)
		if err != nil {
			return removed, err
		}
		if gone {
			removed++
		}
	}
	if ents, err := os.ReadDir(st.blobs.upload); err == nil {
		for _, e := range ents {
			if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > staleUpload {
				_ = os.Remove(filepath.Join(st.blobs.upload, e.Name()))
			}
		}
	}
	return removed, nil
}

// dropBlobFile removes the file of sha when nothing holds it. It holds the hash's upload lock
// from the check to the remove, as PutBlob does from its check to its record, so an upload
// that found the file present has recorded it before the check here, and one that comes
// later finds it gone and writes it again.
func (st *Store) dropBlobFile(ctx context.Context, sha string) (bool, error) {
	defer st.blobs.lock(sha)()
	var held int
	if err := st.db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM artifact_blob_files WHERE sha256 = ?) + (SELECT count(*) FROM artifact_blobs b JOIN artifacts a ON a.id = b.artifact_id WHERE b.sha256 = ? AND NOT a.deleted)`, sha, sha).Scan(&held); err != nil || held > 0 {
		return false, err
	}
	if st.afterBlobCheck != nil {
		st.afterBlobCheck()
	}
	return st.blobs.cas.Remove(sha), nil
}

// RunBlobSweep sweeps at start and every hour until ctx ends, as the request record prunes
// (protocol/records.go). A failed sweep is logged by onErr and tried again at the next tick.
func (st *Store) RunBlobSweep(ctx context.Context, grace time.Duration, onErr func(error)) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		if _, err := st.SweepBlobs(ctx, grace); err != nil && ctx.Err() == nil && onErr != nil {
			onErr(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

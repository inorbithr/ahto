package duck

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/protocol/record"
)

// The disk a row costs, which sizes the default of protocol.limits.idempotency.max_keys
// (docs/gateway.md says the number). Rows are as the gateway writes them: a 64-character
// scope hash, a method, a 32-character caller hash, a 32-byte fingerprint, a boot epoch,
// two timestamps, and a settled answer of 200 bytes. Answers are bounded by max_bytes on
// top of this, so they are not part of a row's fixed cost; the test sets none to measure it.
// Measured 2026-12-11: 341 bytes a row at 50,000 rows (17 MB), 394 at 10,000 (the file's own
// blocks weigh more in a small file).
func TestRowDiskCost(t *testing.T) {
	if testing.Short() {
		t.Skip("fills a file row by row")
	}
	const n = 10_000
	dir := filepath.Join(t.TempDir(), "protocol")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "requests.duckdb")
	tbl, err := Open(t.Context(), path, duckdb.StoreLimits{})
	if err != nil {
		t.Fatal(err)
	}
	epoch := make([]byte, 16)
	_, _ = rand.Read(epoch)
	now := time.Now().UTC()
	for i := range n {
		h := sha256.Sum256([]byte(strconv.Itoa(i)))
		c := sha256.Sum256([]byte("c" + strconv.Itoa(i%50)))
		r := record.Row{Scope: hex.EncodeToString(h[:]), Method: "/ahto.task.v1.TaskService/AddTask", Caller: hex.EncodeToString(c[:16]),
			Print: h[:], State: record.Pending, Epoch: hex.EncodeToString(epoch), Created: now.Add(time.Duration(i) * time.Millisecond)}
		if err := tbl.Insert(t.Context(), r); err != nil {
			t.Fatal(err)
		}
		if _, err := tbl.Settle(t.Context(), r.Scope, nil, false, r.Created); err != nil { // done, answer gone
			t.Fatal(err)
		}
	}
	if err := tbl.Close(); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	per := fi.Size() / n
	t.Logf("%d rows: %d bytes in the file, %d bytes a row, %d MB a million rows", n, fi.Size(), per, per)
	if per > 600 {
		t.Errorf("a row costs %d bytes on disk, over the 600 the docs and the max_keys default are sized on", per)
	}
}

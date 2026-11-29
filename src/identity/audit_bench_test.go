package identity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/p2p"
	identityv1 "github.com/inorbithr/ahto/src/pb/ahto/identity/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// auditFixture is a network of n log entries ten seconds apart, and a node journal of
// n/5 events between them over the same days, with an admin session.
func auditFixture(b *testing.B, n int) (*fixture, context.Context) {
	b.Helper()
	f := newFixture(b)
	start := f.clock
	for i := range n {
		id := []byte("p" + strconv.Itoa(i))
		f.add(b, f.admin, p2p.Draft{Kind: p2p.KindPerson, Time: uint64(start.Unix()) + uint64(i)*10, F: [][]byte{id, id}})
	}
	if err := f.svc.Close(); err != nil {
		b.Fatal(err)
	}
	writeJournal(b, filepath.Join(f.dir, journalDir), start, n/5, 50*time.Second)
	f.clock = start.Add(time.Duration(n) * 10 * time.Second)
	f.boot(b)
	dev := f.person(b, "admin", RoleAdmin, "")
	return f, ctx(origin, sessionID(b, f.session(b, dev)))
}

// writeJournal writes n chained journal lines from start, every step, as the journal does.
func writeJournal(b testing.TB, dir string, start time.Time, n int, step time.Duration) {
	b.Helper()
	files := map[string][]byte{}
	var prev [sha256.Size]byte
	for i := range n {
		t := start.Add(time.Duration(i) * step).UTC()
		line, err := json.Marshal(record{
			Seq: uint64(i + 1), Time: t, Action: "call.denied", Person: "p" + strconv.Itoa(i%97),
			Target: "identity.ListSessions", Outcome: "denied", Reason: "PermissionDenied: not yours", Prev: hex.EncodeToString(prev[:]),
		})
		if err != nil {
			b.Fatal(err)
		}
		prev = sha256.Sum256(line)
		day := t.Format(time.DateOnly) + ".log"
		files[day] = append(append(files[day], line...), '\n')
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o600); err != nil {
			b.Fatal(err)
		}
	}
}

// The first page of the audit events at 100,000 entries: what a console opens on.
func BenchmarkListAuditEvents_100k(b *testing.B) {
	f, as := auditFixture(b, 100_000)
	req := &identityv1.ListAuditEventsRequest{PageSize: 50}
	for b.Loop() {
		if _, err := f.client.ListAuditEvents(as, req); err != nil {
			b.Fatal(err)
		}
	}
}

// One person's events at 100,000 entries: a filter that matches few.
func BenchmarkListAuditEventsPerson_100k(b *testing.B) {
	f, as := auditFixture(b, 100_000)
	req := &identityv1.ListAuditEventsRequest{PageSize: 50, PersonId: "p42"}
	for b.Loop() {
		if _, err := f.client.ListAuditEvents(as, req); err != nil {
			b.Fatal(err)
		}
	}
}

// The last hour exported at 100,000 entries: what a mirror pulls each time.
func BenchmarkExportAuditEventsHour_100k(b *testing.B) {
	f, as := auditFixture(b, 100_000)
	req := &identityv1.ExportAuditEventsRequest{Since: timestamppb.New(f.clock.Add(-time.Hour))}
	for b.Loop() {
		stream, err := f.client.ExportAuditEvents(as, req)
		if err != nil {
			b.Fatal(err)
		}
		for {
			_, err := stream.Recv()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				b.Fatal(err)
			}
		}
	}
}

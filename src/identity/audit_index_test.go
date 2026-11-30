package identity

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// The audit index reads only what was appended since the last call, and starts over when
// the log is restored or a journal file is removed. Every list and export it answers is
// the one built from scratch: all events merged by time, a node event first on a tie,
// filtered and paged, newest first in a list and oldest first in an export.
func TestAuditIndex(t *testing.T) {
	f := newFixture(t)
	dev := f.person(t, "admin", RoleAdmin, "")
	as := ctx(origin, sessionID(t, f.session(t, dev)))
	rng := rand.New(rand.NewPCG(1, 2))
	now := f.clock
	actions := []string{"", "person.add", "role.grant", "call.denied", "session.revoke"}
	people := []string{"", "admin", "p1", "p2"}

	var saved []byte
	for round := range 6 {
		for i := range 40 {
			now = now.Add(time.Duration(rng.IntN(3)) * time.Hour * time.Duration(rng.IntN(2)))
			if rng.IntN(2) == 0 {
				id := []byte("q" + strconv.Itoa(round) + "-" + strconv.Itoa(i))
				d := p2p.Draft{Kind: p2p.KindPerson, Time: uint64(now.Unix()), F: [][]byte{id, id}}
				if rng.IntN(3) == 0 {
					d = p2p.Draft{Kind: p2p.KindGrant, Time: uint64(now.Unix()), Arg: uint64(RoleMember), F: [][]byte{[]byte("admin"), []byte("x" + strconv.Itoa(i))}}
				}
				f.add(t, f.admin, d)
			} else {
				f.svc.journal.note(now, record{Action: actions[1+rng.IntN(len(actions)-1)], Person: people[rng.IntN(len(people))], Outcome: "ok"})
			}
		}
		switch round {
		case 1:
			saved = f.log.Encode()
		case 3:
			// The log goes back to round 1's and grows apart from what the index read.
			if err := f.log.Restore(saved); err != nil {
				t.Fatal(err)
			}
		case 4:
			names, err := f.svc.journal.days()
			if err != nil || len(names) < 2 {
				t.Fatalf("journal files %v: %v", names, err)
			}
			if err := os.Remove(filepath.Join(f.dir, journalDir, names[0])); err != nil {
				t.Fatal(err)
			}
		}

		want := rebuilt(t, f)
		got := exported(t, f, as, &identityv1.ExportAuditEventsRequest{})
		same(t, "round "+strconv.Itoa(round)+" export", got, want)
		for k := range 20 {
			action, person := actions[rng.IntN(len(actions))], people[rng.IntN(len(people))]
			var since, until int64
			if k%2 == 1 {
				lo, hi := want[0].GetTime().GetSeconds(), want[len(want)-1].GetTime().GetSeconds()
				since = lo + rng.Int64N(hi-lo+1)
				until = since + rng.Int64N(hi-since+2)
			}
			var match []*identityv1.AuditEvent
			for _, e := range want {
				s := e.GetTime().GetSeconds()
				if s >= since && (until == 0 || s < until) {
					match = append(match, e)
				}
			}
			ts := func(s int64) *timestamppb.Timestamp {
				if s == 0 {
					return nil
				}
				return &timestamppb.Timestamp{Seconds: s}
			}
			same(t, "export in range", exported(t, f, as, &identityv1.ExportAuditEventsRequest{Since: ts(since), Until: ts(until)}), match)

			match = slices.DeleteFunc(slices.Clone(match), func(e *identityv1.AuditEvent) bool {
				return action != "" && e.GetAction() != action || person != "" && e.GetActorPersonId() != person
			})
			slices.Reverse(match)
			req := &identityv1.ListAuditEventsRequest{PageSize: int32(1 + rng.IntN(30)), Action: action, PersonId: person, Since: ts(since), Until: ts(until)}
			var pages []*identityv1.AuditEvent
			for {
				resp, err := f.client.ListAuditEvents(as, req)
				if err != nil {
					t.Fatal(err)
				}
				if resp.GetTotalSize() != int64(len(match)) {
					t.Fatalf("%v: total %d, want %d", req, resp.GetTotalSize(), len(match))
				}
				pages = append(pages, resp.GetEvents()...)
				if req.PageToken = resp.GetNextPageToken(); req.PageToken == "" {
					break
				}
			}
			same(t, "list "+action+" "+person, pages, match)
		}
	}
}

// rebuilt is every audit event built from scratch, oldest first: the log's entries in
// order and the journal's lines in order, merged by time with a node event first on a tie.
func rebuilt(t *testing.T, f *fixture) []*identityv1.AuditEvent {
	t.Helper()
	var x netIndex
	rows := x.update(f.log)
	raws := f.log.Since(0)
	rd := &auditReader{}
	var net []*identityv1.AuditEvent
	for i := range rows {
		e, err := rd.event(&rows[i])
		if err != nil {
			t.Fatal(err)
		}
		if h := sha256.Sum256(raws[i]); !bytes.Equal(e.GetEntryHash(), h[:]) {
			t.Fatalf("row %d is not entry %d", i, i)
		}
		net = append(net, e)
	}
	var node []*identityv1.AuditEvent
	for line := range bytes.Lines(lines(t, f)) {
		e, err := nodeEvent(bytes.TrimSuffix(line, []byte("\n")))
		if err != nil {
			t.Fatal(err)
		}
		node = append(node, e)
	}
	all := append(node, net...)
	slices.SortStableFunc(all, func(a, b *identityv1.AuditEvent) int {
		return cmp.Compare(a.GetTime().GetSeconds(), b.GetTime().GetSeconds())
	})
	return all
}

// exported is the events an export streams.
func exported(t *testing.T, f *fixture, c context.Context, req *identityv1.ExportAuditEventsRequest) []*identityv1.AuditEvent {
	t.Helper()
	stream, err := f.client.ExportAuditEvents(c, req)
	if err != nil {
		t.Fatal(err)
	}
	var out []*identityv1.AuditEvent
	for {
		resp, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, resp.GetEvent())
	}
}

func same(t *testing.T, what string, got, want []*identityv1.AuditEvent) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: %d events, want %d", what, len(got), len(want))
	}
	for i := range got {
		if !proto.Equal(got[i], want[i]) {
			t.Fatalf("%s: event %d\n got %v\nwant %v", what, i, got[i], want[i])
		}
	}
}

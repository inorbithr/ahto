package history_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/inorbithr/ahto/sdk/go/ahto/history/v1"
	"github.com/inorbithr/ahto/src/history"
	"github.com/inorbithr/ahto/src/protocol"
)

// clock is the injected wall clock.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

var start = time.Date(2030, 3, 10, 12, 0, 0, 0, time.UTC)

func open(t testing.TB, s history.Settings, c *clock) *history.Store {
	t.Helper()
	st, err := history.Open(context.Background(), s, history.Options{Now: c.now})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func settings(t testing.TB) history.Settings {
	t.Helper()
	return history.Settings{Enabled: true, Path: filepath.Join(t.TempDir(), "h", "history.duckdb"), KeepDays: 30, MaxBytes: history.DefaultMaxBytes}
}

func part(s string) *pb.HistoryPart {
	d := sha256.Sum256([]byte(s))
	return &pb.HistoryPart{Digest: d[:], Data: []byte(s)}
}

func event(id, session string, at time.Time, text string, parts ...*pb.HistoryPart) *pb.HistoryEvent {
	e := &pb.HistoryEvent{Id: id, SessionId: session, Happened: timestamppb.New(at), Kind: "request", Text: text}
	for _, p := range parts {
		e.Parts = append(e.Parts, p.Digest)
	}
	return e
}

func put(t testing.TB, st *history.Store, owner string, parts []*pb.HistoryPart, events ...*pb.HistoryEvent) *pb.PutHistoryBatchResponse {
	t.Helper()
	res, err := st.PutBatch(context.Background(), owner, &pb.PutHistoryBatchRequest{Parts: parts, Events: events})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func statusOf(t testing.TB, st *history.Store, owner string) *pb.GetHistoryStatusResponse {
	t.Helper()
	res, err := st.Status(context.Background(), owner)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func eventsOf(t testing.TB, st *history.Store, owner, session string) []*pb.HistoryEvent {
	t.Helper()
	events, _, err := st.Events(context.Background(), owner, session, nil, false, 500, 0)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func person(name string) context.Context {
	if name == "" {
		return context.Background()
	}
	return metadata.NewIncomingContext(context.Background(), metadata.Pairs(protocol.MDPerson, name))
}

// Every call answers from the caller's own rows: another person's session and part are
// NOT_FOUND, whoever asks, and no request names an owner.
func TestOwners(t *testing.T) {
	c := &clock{start}
	st := open(t, settings(t), c)
	defer func() { _ = st.Close() }()
	srv := history.NewServer(st, settings(t))
	ann, bob := person("ann"), person("admin")
	p := part("the words of ann")
	if _, err := srv.PutHistoryBatch(ann, &pb.PutHistoryBatchRequest{Parts: []*pb.HistoryPart{p}, Events: []*pb.HistoryEvent{event("e1", "s1", start, "a", p)}}); err != nil {
		t.Fatal(err)
	}
	digest := hex.EncodeToString(p.Digest)
	_, err := srv.ListHistoryEvents(bob, &pb.ListHistoryEventsRequest{SessionId: "s1"})
	notFound(t, "events", err)
	_, err = srv.GetHistoryPart(bob, &pb.GetHistoryPartRequest{DigestHex: digest})
	notFound(t, "part", err)
	_, err = srv.ForgetHistory(bob, &pb.ForgetHistoryRequest{What: &pb.ForgetHistoryRequest_SessionId{SessionId: "s1"}})
	notFound(t, "forget", err)
	many, err := srv.GetHistoryParts(bob, &pb.GetHistoryPartsRequest{Digests: [][]byte{p.Digest}})
	if err != nil || len(many.Parts) != 0 || len(many.Rest) != 0 {
		t.Errorf("bob's parts = %v, %v: want none", many, err)
	}
	has, err := srv.HasHistoryParts(bob, &pb.HasHistoryPartsRequest{Digests: [][]byte{p.Digest}})
	if err != nil || len(has.Missing) != 1 {
		t.Errorf("bob's has = %v, %v: want the part missing", has, err)
	}
	list, err := srv.ListHistorySessions(bob, &pb.ListHistorySessionsRequest{})
	if err != nil || len(list.Sessions) != 0 || list.TotalSize != 0 {
		t.Errorf("bob's sessions = %v, %v: want none", list, err)
	}
	// The same ids are free for another owner, and forgetting everything is the caller's own.
	res, err := srv.PutHistoryBatch(bob, &pb.PutHistoryBatchRequest{Events: []*pb.HistoryEvent{event("e1", "s1", start, "b")}})
	if err != nil || res.KeptEvents != 1 {
		t.Fatalf("bob's put = %v, %v", res, err)
	}
	if _, err := srv.ForgetHistory(bob, &pb.ForgetHistoryRequest{What: &pb.ForgetHistoryRequest_Everything{Everything: true}, Confirm: "forget-all"}); err != nil {
		t.Fatal(err)
	}
	got, err := srv.GetHistoryPart(ann, &pb.GetHistoryPartRequest{DigestHex: digest})
	if err != nil || string(got.Data) != "the words of ann" {
		t.Errorf("ann's part = %v, %v", got, err)
	}
	sessions, err := srv.ListHistorySessions(ann, &pb.ListHistorySessionsRequest{})
	if err != nil || len(sessions.Sessions) != 1 || sessions.Sessions[0].Events != 1 {
		t.Errorf("ann's sessions = %v, %v", sessions, err)
	}
}

func notFound(t *testing.T, what string, err error) {
	t.Helper()
	if status.Code(err) != codes.NotFound {
		t.Errorf("%s: %v, want NOT_FOUND", what, err)
	}
}

// Many parts come in one call, in the order asked and each once; what does not fit is named
// to be asked again.
func TestParts(t *testing.T) {
	st := open(t, settings(t), &clock{start})
	defer func() { _ = st.Close() }()
	var big []*pb.HistoryPart
	for _, w := range []string{"one ", "two ", "three "} {
		p := part(strings.Repeat(w, history.MaxPartBytes/len(w)))
		put(t, st, "local", []*pb.HistoryPart{p})
		big = append(big, p)
	}
	absentDigest := part("never sent").Digest
	ask := [][]byte{big[2].Digest, absentDigest, big[0].Digest, big[2].Digest, big[1].Digest}
	ctx := context.Background()
	got, err := st.Parts(ctx, "local", ask, pb.HistoryEncoding_HISTORY_ENCODING_UNSPECIFIED)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Parts) != 2 || !bytes.Equal(got.Parts[0].Data, big[2].Data) || !bytes.Equal(got.Parts[1].Data, big[0].Data) {
		t.Errorf("first answer has %d parts, want three and one", len(got.Parts))
	}
	if len(got.Rest) != 1 || !bytes.Equal(got.Rest[0], big[1].Digest) {
		t.Errorf("rest = %d digests, want two only", len(got.Rest))
	}
	// As kept, the three frames are small and fit in one answer.
	z, err := st.Parts(ctx, "local", ask, pb.HistoryEncoding_HISTORY_ENCODING_ZSTD)
	if err != nil || len(z.Parts) != 3 || len(z.Rest) != 0 || z.Encoding != pb.HistoryEncoding_HISTORY_ENCODING_ZSTD {
		t.Fatal(len(z.GetParts()), len(z.GetRest()), err)
	}
	if z.Parts[0].RawBytes != uint64(len(big[2].Data)) || len(z.Parts[0].Data) >= len(big[2].Data) {
		t.Errorf("frame of %d bytes says %d raw", len(z.Parts[0].Data), z.Parts[0].RawBytes)
	}
}

func TestOff(t *testing.T) {
	srv := history.NewServer(nil, settings(t))
	got, err := srv.GetHistoryStatus(context.Background(), &pb.GetHistoryStatusRequest{})
	if err != nil || got.Enabled || got.MaxBatchBytes == 0 {
		t.Errorf("status = %v, %v", got, err)
	}
	_, err = srv.PutHistoryBatch(context.Background(), &pb.PutHistoryBatchRequest{})
	if status.Code(err) != codes.FailedPrecondition {
		t.Errorf("put = %v", err)
	}
}

// A secret never reaches the file. The text is made up.
func TestSecrets(t *testing.T) {
	const made = "ghp_" + "aB3dE5fG7hJ9kL2mN4pQ6rS8tU1vW3xY5z0C"
	c := &clock{start}
	s := settings(t)
	st := open(t, s, c)
	secret := part("token = " + made)
	res := put(t, st, "local", []*pb.HistoryPart{secret},
		event("e1", "s1", start, "fine", secret),
		event("e2", "s1", start.Add(time.Second), "key "+made),
		event(made, "s1", start, "x"))
	if res.KeptEvents != 2 || res.KeptParts != 0 || len(res.Rejected) != 2 {
		t.Errorf("put = %v", res)
	}
	got := eventsOf(t, st, "local", "s1")
	if len(got) != 2 || len(got[0].Parts) != 1 || len(got[0].Parts[0]) != 0 || got[0].WithheldReasons[0] != pb.HistoryReason_HISTORY_REASON_SECRET_FOUND {
		t.Errorf("the event with a secret part = %v", got)
	}
	if got[1].Text != "" || got[1].Kind != "" || got[1].HeldBack != pb.HistoryReason_HISTORY_REASON_SECRET_FOUND {
		t.Errorf("the event with a secret field = %v", got[1])
	}
	if h := statusOf(t, st, "local").HeldBack; h != 2 {
		t.Errorf("held_back = %d, want 2", h)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	absent(t, s.Path, made)
}

// absent fails when any file of the store's folder holds one of the words.
func absent(t *testing.T, path string, words ...string) {
	t.Helper()
	err := filepath.WalkDir(filepath.Dir(path), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, w := range words {
			if bytes.Contains(b, []byte(w)) {
				t.Errorf("%s holds %q", p, w)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRepeatAndVersions(t *testing.T) {
	c := &clock{start}
	st := open(t, settings(t), c)
	defer func() { _ = st.Close() }()
	a, b := part("request body"), part("answer body")
	req := event("r1", "s1", start, "sent", a)
	if res := put(t, st, "local", []*pb.HistoryPart{a}, req); res.KeptEvents != 1 || res.KeptParts != 1 {
		t.Fatalf("first = %v", res)
	}
	if res := put(t, st, "local", []*pb.HistoryPart{a}, req); res.KeptEvents != 0 || res.KnownEvents != 1 || res.KnownParts != 1 {
		t.Errorf("again = %v", res)
	}
	end := event("r1", "s1", start, "answered", a, b)
	end.Version = 2
	old := event("r1", "s1", start, "stale", a)
	old.Version = 1
	// The part of a large row comes first, its event in a later batch.
	put(t, st, "local", []*pb.HistoryPart{b})
	c.t = c.t.Add(14 * time.Minute)
	if res := put(t, st, "local", nil, old, end); res.KeptEvents != 1 || res.KnownEvents != 1 || len(res.Rejected) != 0 {
		t.Errorf("new version = %v", res)
	}
	if res := put(t, st, "local", nil, old, end); res.KeptEvents != 0 || res.KnownEvents != 2 {
		t.Errorf("same and lower = %v", res)
	}
	got := eventsOf(t, st, "local", "s1")
	if len(got) != 1 || got[0].Text != "answered" || got[0].Version != 2 || len(got[0].Parts) != 2 {
		t.Errorf("events = %v", got)
	}
	if s := statusOf(t, st, "local"); s.Events != 1 || s.Sessions != 1 || s.Parts != 2 {
		t.Errorf("status = %v", s)
	}
}

// A part that no event names stays at least 15 minutes, then goes.
func TestWaitingPart(t *testing.T) {
	c := &clock{start}
	s := settings(t)
	st := open(t, s, c)
	p := part("waits for its event")
	put(t, st, "local", []*pb.HistoryPart{p})
	for _, tc := range []struct {
		after time.Duration
		want  uint64
	}{{14 * time.Minute, 1}, {2 * time.Minute, 0}} {
		c.t = c.t.Add(tc.after)
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		st = open(t, s, c) // Open sweeps, as the ticker does.
		if got := statusOf(t, st, "local").Parts; got != tc.want {
			t.Errorf("parts after %s = %d, want %d", tc.after, got, tc.want)
		}
	}
	_ = st.Close()
}

// The rows are on disk when PutBatch answers: a process killed right after loses nothing.
func TestKillAfterAnswer(t *testing.T) {
	if path := os.Getenv("HISTORY_KILL_PATH"); path != "" {
		st := open(t, history.Settings{Enabled: true, Path: path}, &clock{start})
		p := part("the answer that was stopped")
		put(t, st, "local", []*pb.HistoryPart{p}, event("e1", "s1", start, "kept", p))
		proc, _ := os.FindProcess(os.Getpid())
		_ = proc.Kill()
		select {}
	}
	s := settings(t)
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestKillAfterAnswer$") //nolint:gosec // this test binary
	cmd.Env = append(os.Environ(), "HISTORY_KILL_PATH="+s.Path)
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(err.Error(), "killed") {
		t.Fatalf("child = %v: %s", err, out)
	}
	st := open(t, s, &clock{start})
	defer func() { _ = st.Close() }()
	got := eventsOf(t, st, "local", "s1")
	if len(got) != 1 || got[0].Text != "kept" {
		t.Fatalf("events = %v", got)
	}
	res, err := st.Part(context.Background(), "local", got[0].Parts[0], 0)
	if err != nil || string(res.Data) != "the answer that was stopped" {
		t.Errorf("part = %v, %v", res, err)
	}
}

// After a forget no file of the store holds the forgotten words, and they stay refused.
func TestForget(t *testing.T) {
	c := &clock{start}
	s := settings(t)
	st := open(t, s, c)
	gone, stays := part("zebra-quartz-body "+strings.Repeat("x", 40)), part("plain body")
	put(t, st, "local", []*pb.HistoryPart{gone, stays},
		event("e1", "s1", start, "walrus-granite-text", gone),
		event("e2", "s2", start, "other", stays))
	c.t = c.t.Add(time.Minute)
	f, err := st.Forget(context.Background(), "local", "s1")
	if err != nil || f.Events != 1 || f.Parts != 1 || !f.Rewritten {
		t.Fatalf("forget = %+v, %v", f, err)
	}
	later := event("e1", "s1", c.t, "walrus-granite-text", gone)
	later.Version = 9
	res := put(t, st, "local", []*pb.HistoryPart{gone}, later, event("e3", "s1", start, "sent before the forget"))
	if res.KeptEvents != 0 || res.KeptParts != 0 || len(res.Rejected) != 2 || res.Rejected[0].Reason != pb.HistoryReason_HISTORY_REASON_FORGOTTEN {
		t.Errorf("after the forget = %v", res)
	}
	// A client's clock a little ahead counts as now, far ahead as no time.
	c.t = c.t.Add(time.Second)
	if res := put(t, st, "local", nil, event("e4", "s1", c.t.Add(10*time.Second), "the session goes on")); res.KeptEvents != 1 {
		t.Errorf("a later event = %v", res)
	}
	if res := put(t, st, "local", nil, event("e5", "s1", c.t.Add(time.Hour), "no time")); res.KeptEvents != 0 {
		t.Errorf("a wrong clock in a forgotten session = %v", res)
	}
	if again, err := st.Forget(context.Background(), "local", "s1"); err != nil || again.Events != 1 {
		t.Errorf("again = %+v, %v", again, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	// The zstd frame of the forgotten part must be gone too.
	enc, _ := zstdOf(gone.Data)
	absent(t, s.Path, "walrus-granite-text", "zebra-quartz-body", string(enc))
}

func TestEndByDays(t *testing.T) {
	c := &clock{start}
	s := settings(t)
	s.KeepDays = 2
	st := open(t, s, c)
	defer func() { _ = st.Close() }()
	p := part("old body")
	put(t, st, "local", []*pb.HistoryPart{p}, event("old", "s1", start.AddDate(0, 0, -2), "x", p))
	put(t, st, "local", nil, event("new", "s2", start, "y"))
	res := put(t, st, "local", nil, event("too-old", "s3", start.AddDate(0, 0, -3), "z"))
	if len(res.Rejected) != 1 || res.Rejected[0].Reason != pb.HistoryReason_HISTORY_REASON_PAST_END {
		t.Errorf("too old = %v", res)
	}
	c.t = start.AddDate(0, 0, 1)
	put(t, st, "local", nil, event("next", "s2", c.t, "y"))
	got := statusOf(t, st, "local")
	if got.Events != 2 || got.Parts != 0 || got.AgeRemovedEvents != 1 || got.AgeRemovedBytes == 0 || !got.KeptFrom.AsTime().Equal(start.Truncate(24*time.Hour)) {
		t.Errorf("status = %v", got)
	}
}

// Over max_bytes nothing is refused: the oldest whole day goes first, then the oldest
// session, never the newest one.
func TestEndBySize(t *testing.T) {
	c := &clock{start}
	s := settings(t)
	s.MaxBytes = 4000
	st := open(t, s, c)
	defer func() { _ = st.Close() }()
	text := strings.Repeat("w", 1000)
	at := []time.Time{start.AddDate(0, 0, -2), start.AddDate(0, 0, -1), start.Add(-time.Hour), start}
	for i, when := range at {
		res := put(t, st, "local", nil, event(fmt.Sprint("e", i), fmt.Sprint("s", i), when, text))
		if res.KeptEvents != 1 {
			t.Fatalf("put %d = %v", i, res)
		}
	}
	got := statusOf(t, st, "local")
	if got.Events != 3 || got.SizeRemovedEvents != 1 || got.SizeRemovedBytes < 1000 || got.SizeRemovedAt == nil || got.UsedBytes > 4000 || got.PercentFull < 80 {
		t.Errorf("status = %v", got)
	}
	// The oldest day is gone and stays gone.
	res := put(t, st, "local", nil, event("back", "s0", at[0], "again"))
	if res.KeptEvents != 0 {
		t.Errorf("a removed day came back: %v", res)
	}
	// One session over the end by itself is kept: it is the newest.
	c.t = start.Add(time.Second)
	put(t, st, "local", nil, event("big", "s9", c.t, strings.Repeat("b", 4096)))
	if got := eventsOf(t, st, "local", "s9"); len(got) != 1 {
		t.Errorf("the newest session = %v", got)
	}
	if got := statusOf(t, st, "local"); got.Sessions != 1 {
		t.Errorf("status = %v", got)
	}
}

// Once a forget is marked it is finished, also when the caller gives up in the middle.
func TestForgetGivenUp(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	giveUp, asked := false, 0
	// The clock is read before the mark is written and again after it: the second reading
	// is where this caller leaves.
	st, err := history.Open(context.Background(), settings(t), history.Options{Now: func() time.Time {
		if giveUp {
			if asked++; asked == 2 {
				cancel()
			}
		}
		return start
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	put(t, st, "ann", nil, event("e1", "s1", start, "forgotten"))
	put(t, st, "bob", nil, event("e2", "s2", start, "kept"))
	giveUp = true
	f, err := st.Forget(ctx, "ann", "s1")
	giveUp = false
	if ctx.Err() == nil {
		t.Fatal("the caller never gave up")
	}
	if err != nil || !f.Rewritten || f.Events != 1 {
		t.Fatalf("forget = %+v, %v", f, err)
	}
	if got := statusOf(t, st, "bob"); got.Events != 1 {
		t.Fatalf("bob's status = %v", got)
	}
}

// A second process that cannot have the file removes nothing beside it: a rewrite in the
// making and spilled pages are the holder's.
func TestSecondOpenRemovesNothing(t *testing.T) {
	if path := os.Getenv("HISTORY_SECOND_PATH"); path != "" {
		st, err := history.Open(context.Background(), history.Settings{Enabled: true, Path: path}, history.Options{})
		if err == nil {
			_ = st.Close()
			t.Fatal("the held file opened")
		}
		return
	}
	s := settings(t)
	st := open(t, s, &clock{start})
	defer func() { _ = st.Close() }()
	spill := filepath.Join(s.Path+".tmp", "spilled")
	if err := os.MkdirAll(filepath.Dir(spill), 0o700); err != nil {
		t.Fatal(err)
	}
	files := []string{s.Path + ".compact", spill}
	for _, f := range files {
		if err := os.WriteFile(f, []byte("the holder's"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSecondOpenRemovesNothing$") //nolint:gosec // this test binary
	cmd.Env = append(os.Environ(), "HISTORY_SECOND_PATH="+s.Path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child = %v: %s", err, out)
	}
	for _, f := range files {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("the second open removed it: %v", err)
		}
	}
}

// A page of events is cut by its bytes too, so it fits in one message, and the pages
// together hold every event.
func TestPageFitsAMessage(t *testing.T) {
	st := open(t, settings(t), &clock{start})
	defer func() { _ = st.Close() }()
	long := strings.Repeat("word ", 819)
	for b := range 10 {
		var events []*pb.HistoryEvent
		for i := range 50 {
			e := event(fmt.Sprintf("e%d-%d", b, i), "s", start, long)
			e.Command, e.Error = long, long
			events = append(events, e)
		}
		put(t, st, "local", nil, events...)
	}
	srv := history.NewServer(st, settings(t))
	seen := map[string]bool{}
	req := &pb.ListHistoryEventsRequest{SessionId: "s", PageSize: 500}
	for {
		res, err := srv.ListHistoryEvents(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		if n := proto.Size(res); n > history.MaxBatchBytes {
			t.Fatalf("a page of %d events is %d bytes", len(res.Events), n)
		}
		for _, e := range res.Events {
			seen[e.Id] = true
		}
		if req.PageToken = res.NextPageToken; req.PageToken == "" {
			break
		}
	}
	if len(seen) != 500 {
		t.Errorf("the pages hold %d events, want 500", len(seen))
	}
}

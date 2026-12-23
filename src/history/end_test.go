package history_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pb "github.com/inorbithr/ahto/sdk/go/ahto/history/v1"
	"github.com/inorbithr/ahto/src/history"
)

// noise is n bytes that compress badly, different for each seed.
func noise(seed string, n int) string {
	var b []byte
	for i := 0; len(b) < n; i++ {
		b = fmt.Appendf(b, "%x", part(fmt.Sprint(seed, i)).Digest)
	}
	return string(b[:n])
}

// Parts that wait for their event count apart from max_bytes, and once an event names them
// they count as any other.
func TestWaitingPartsKeepHistory(t *testing.T) {
	c := &clock{start}
	s := settings(t)
	s.MaxBytes = 20000
	st := open(t, s, c)
	defer func() { _ = st.Close() }()
	for i := range 5 {
		put(t, st, "local", nil, event(fmt.Sprint("e", i), fmt.Sprint("s", i), start.AddDate(0, 0, i-4), strings.Repeat("w", 1000)))
	}
	before := statusOf(t, st, "local")
	body := part(noise("a", 60000))
	put(t, st, "local", []*pb.HistoryPart{body})
	after := statusOf(t, st, "local")
	if after.Events != before.Events || after.UsedBytes != before.UsedBytes || after.Parts != 1 {
		t.Errorf("with a waiting part: %d events, %d bytes, %d parts; before %d and %d", after.Events, after.UsedBytes, after.Parts, before.Events, before.UsedBytes)
	}
	// Its event comes: the body counts, and the oldest days go for it.
	put(t, st, "local", nil, event("big", "s4", start, "x", body))
	named := statusOf(t, st, "local")
	if named.UsedBytes < 20000 || named.Events >= before.Events || named.SizeRemovedEvents == 0 {
		t.Errorf("with the part named: %v", named)
	}
	// Named, it waits no more: neither the wait's end nor its limit takes it.
	c.t = c.t.Add(time.Hour)
	put(t, st, "local", nil, event("later", "s4", c.t, "x"))
	if missing, err := st.Missing(context.Background(), "local", [][]byte{body.Digest}); err != nil || len(missing) != 0 {
		t.Errorf("the named part is gone: %v %v", missing, err)
	}
}

// Past their limit the waiting parts put first go; another owner's stay.
func TestWaitingPartsLimit(t *testing.T) {
	c := &clock{start}
	st, err := history.Open(context.Background(), settings(t), history.Options{Now: c.now, MaxWaiting: 12000})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	put(t, st, "other", []*pb.HistoryPart{part(noise("other", 9000))})
	var digests [][]byte
	for i := range 5 {
		p := part(noise(fmt.Sprint("p", i), 6000)) // about 3 kB compressed
		digests = append(digests, p.Digest)
		put(t, st, "local", []*pb.HistoryPart{p})
		c.t = c.t.Add(time.Second)
	}
	missing, err := st.Missing(context.Background(), "local", digests)
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) == 0 || len(missing) == len(digests) {
		t.Fatalf("%d of %d parts went", len(missing), len(digests))
	}
	for i, d := range missing {
		if !bytes.Equal(d, digests[i]) {
			t.Errorf("part %d went before an older one", i)
		}
	}
	if n := statusOf(t, st, "other").Parts; n != 1 {
		t.Errorf("the other owner keeps %d parts, want 1", n)
	}
}

// A session's title is scanned whole and cut after that.
func TestSecretAcrossTheCutOfATitle(t *testing.T) {
	token := "gh" + "p_" + "aB3dE5fG7hJ9kL2mN4pQ6rS8tU1vW3xY5z0C" // made up
	st := open(t, settings(t), &clock{start})
	defer func() { _ = st.Close() }()
	if _, err := st.PutBatch(context.Background(), "local", &pb.PutHistoryBatchRequest{
		Sessions: []*pb.HistorySession{{Id: "s1", Title: strings.Repeat("t", 218) + " " + token}, {Id: "s2", Title: strings.Repeat("long ", 100)}},
		Events:   []*pb.HistoryEvent{event("e1", "s1", start, "x"), event("e2", "s2", start, "x")},
	}); err != nil {
		t.Fatal(err)
	}
	list, _, err := st.Sessions(context.Background(), "local", "", 10, 0)
	if err != nil || len(list) != 2 {
		t.Fatal(list, err)
	}
	for _, x := range list {
		if want := map[string]int{"s1": 0, "s2": 256}[x.Id]; len(x.Title) != want {
			t.Errorf("%s has a title of %d bytes, want %d", x.Id, len(x.Title), want)
		}
	}
}

// What left by age is not readable in the file once Run had its turn, and the file is
// written anew at most once a day.
func TestEndedRowsLeaveTheFile(t *testing.T) {
	c := &clock{start}
	s := settings(t)
	s.KeepDays = 2
	inFile := func(word string) bool {
		t.Helper()
		files, err := filepath.Glob(s.Path + "*")
		if err != nil || len(files) == 0 {
			t.Fatal(files, err)
		}
		for _, f := range files {
			if b, err := os.ReadFile(f); err == nil && bytes.Contains(b, []byte(word)) { //nolint:gosec // the test's own file
				return true
			}
		}
		return false
	}
	// Each step opens the store, puts one row, gives Run a turn and closes it.
	step := func(at time.Time, id, text string) {
		t.Helper()
		c.t = at
		st := open(t, s, c)
		put(t, st, "local", nil, event(id, id, at, text))
		if err := st.Turn(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
	}
	step(start, "e1", "badger-marble-text")
	if !inFile("badger-marble-text") {
		t.Fatal("a kept text is not readable in the file, so the test shows nothing")
	}
	step(start.AddDate(0, 0, 1), "e2", "ocelot-basalt-text")
	step(start.AddDate(0, 0, 3), "e3", "walrus-granite-text")
	if inFile("badger-marble-text") {
		t.Error("a text past keep_days is still in the file")
	}
	info := func() os.FileInfo {
		i, err := os.Stat(s.Path)
		if err != nil {
			t.Fatal(err)
		}
		return i
	}
	first := info()
	step(start.AddDate(0, 0, 3).Add(12*time.Hour+time.Minute), "e4", "x") // the next UTC day, 12 hours on
	if !os.SameFile(first, info()) {
		t.Error("written anew twice within a day")
	}
	if !inFile("ocelot-basalt-text") {
		t.Fatal("the second text left the file without a rewrite, so the last step shows nothing")
	}
	step(start.AddDate(0, 0, 4).Add(time.Minute), "e5", "y")
	if os.SameFile(first, info()) || inFile("ocelot-basalt-text") {
		t.Error("not written anew a day later")
	}
}

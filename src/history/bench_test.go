package history_test

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
	"time"

	pb "github.com/inorbithr/ahto/sdk/go/ahto/history/v1"
	"github.com/inorbithr/ahto/src/history"
)

// conversation makes a request body as the Inspector sends it: parts of about 2 kB of
// made-up words, baseParts of them that every request repeats and one more for each event.
type conversation struct {
	r    *rand.Rand
	base []*pb.HistoryPart
}

const (
	baseParts = 200
	partBytes = 2 << 10
	perBatch  = 100
)

var words = strings.Fields("the a of request answer file line function returns error store part event session history reads writes test build check main package value list owner gateway call token model tool result patch diff branch commit")

func (c *conversation) part() *pb.HistoryPart {
	var b strings.Builder
	for b.Len() < partBytes {
		b.WriteString(words[c.r.IntN(len(words))])
		b.WriteByte(' ')
		if c.r.IntN(8) == 0 {
			fmt.Fprintf(&b, "x%d ", c.r.IntN(100000))
		}
	}
	return part(b.String())
}

func talk(b *testing.B, st *history.Store) *conversation {
	b.Helper()
	c := &conversation{r: rand.New(rand.NewPCG(1, 2))} //nolint:gosec // test text
	for range baseParts {
		c.base = append(c.base, c.part())
	}
	put(b, st, "local", c.base)
	return c
}

// batch is perBatch events of one growing conversation, with only the new parts.
func (c *conversation) batch(n int) *pb.PutHistoryBatchRequest {
	req := &pb.PutHistoryBatchRequest{}
	var list [][]byte
	for _, p := range c.base {
		list = append(list, p.Digest)
	}
	for i := range perBatch {
		p := c.part()
		req.Parts = append(req.Parts, p)
		list = append(list, p.Digest)
		e := event(fmt.Sprintf("e%d-%d", n, i), fmt.Sprint("s", n), start.Add(time.Duration(n*perBatch+i)*time.Millisecond), "a request")
		e.Parts = list[:len(list):len(list)]
		req.Events = append(req.Events, e)
	}
	return req
}

func benchSettings(b *testing.B) history.Settings {
	b.Helper()
	s := settings(b)
	s.MaxBytes = 0
	return s
}

func BenchmarkPutBatch(b *testing.B) {
	s := benchSettings(b)
	st := open(b, s, &clock{start.Add(time.Hour)})
	c := talk(b, st)
	b.ReportAllocs()
	n := 0
	var took time.Duration
	for b.Loop() {
		b.StopTimer()
		req := c.batch(n)
		n++
		b.StartTimer()
		at := time.Now()
		res, err := st.PutBatch(context.Background(), "local", req)
		took += time.Since(at)
		if err != nil || res.KeptEvents != perBatch {
			b.Fatal(res, err)
		}
	}
	events := float64(n * perBatch)
	b.ReportMetric(events/took.Seconds(), "rows/s")
	got := statusOf(b, st, "local")
	b.ReportMetric(float64(got.UsedBytes)/events, "used_B/event")
	if err := st.Close(); err != nil {
		b.Fatal(err)
	}
	info, err := os.Stat(s.Path)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportMetric(float64(info.Size())/events, "file_B/event")
}

// Opening one event is its row and every part of its conversation.
func BenchmarkOpenEvent(b *testing.B) {
	st := open(b, benchSettings(b), &clock{start.Add(time.Hour)})
	defer func() { _ = st.Close() }()
	c := talk(b, st)
	for n := range 10 {
		if _, err := st.PutBatch(context.Background(), "local", c.batch(n)); err != nil {
			b.Fatal(err)
		}
	}
	ctx := context.Background()
	b.Run("row", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, _, err := st.Events(ctx, "local", "s5", nil, true, 1, 0); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("parts", func(b *testing.B) {
		events, _, err := st.Events(ctx, "local", "s5", nil, true, 1, 0)
		if err != nil || len(events) != 1 {
			b.Fatal(err)
		}
		b.ReportAllocs()
		for b.Loop() {
			for _, d := range events[0].Parts {
				if _, err := st.Part(ctx, "local", d, 0); err != nil {
					b.Fatal(err)
				}
			}
		}
		b.ReportMetric(float64(len(events[0].Parts)), "parts")
	})
	b.Run("parts_one_call", func(b *testing.B) {
		events, _, err := st.Events(ctx, "local", "s5", nil, true, 1, 0)
		if err != nil || len(events) != 1 {
			b.Fatal(err)
		}
		b.ReportAllocs()
		for b.Loop() {
			got := 0
			for want := events[0].Parts; len(want) > 0; {
				res, err := st.Parts(ctx, "local", want, 0)
				if err != nil || len(res.Parts) == 0 {
					b.Fatal(res, err)
				}
				got, want = got+len(res.Parts), res.Rest
			}
			if got != len(events[0].Parts) {
				b.Fatal(got)
			}
		}
		b.ReportMetric(float64(len(events[0].Parts)), "parts")
	})
}

// Forgetting one small session is a rewrite of the whole file, as the daily one after an end:
// here 64 MB of parts that do not compress.
func BenchmarkRewrite(b *testing.B) {
	s := benchSettings(b)
	st := open(b, s, &clock{start.Add(time.Hour)})
	defer func() { _ = st.Close() }()
	r := rand.NewChaCha8([32]byte{1})
	for i := range 16 {
		var parts []*pb.HistoryPart
		for range 4 {
			raw := make([]byte, 1<<20)
			_, _ = r.Read(raw)
			parts = append(parts, part(string(raw)))
		}
		put(b, st, "local", parts, event(fmt.Sprint("e", i), "kept", start, "x", parts...))
	}
	n := 0
	for b.Loop() {
		b.StopTimer()
		id := fmt.Sprint("gone", n)
		n++
		put(b, st, "local", nil, event(id, id, start, "x"))
		b.StartTimer()
		if f, err := st.Forget(context.Background(), "local", id); err != nil || !f.Rewritten {
			b.Fatal(f, err)
		}
	}
}

// A batch sent again after a lost answer: every event and part is there already.
func BenchmarkPutBatchAgain(b *testing.B) {
	st := open(b, benchSettings(b), &clock{start.Add(time.Hour)})
	defer func() { _ = st.Close() }()
	c := talk(b, st)
	req := c.batch(0)
	req.Parts = append(req.Parts, c.base...)
	if _, err := st.PutBatch(context.Background(), "local", req); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if res, err := st.PutBatch(context.Background(), "local", req); err != nil || res.KnownEvents != perBatch {
			b.Fatal(res, err)
		}
	}
}

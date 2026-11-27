package gocacheprog

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"io"
	"testing"

	"github.com/inorbithr/ahto/src/cas"
)

type benchSession struct {
	in   *io.PipeWriter
	out  *bufio.Reader
	enc  *json.Encoder
	next int64
	done chan struct{}
}

func benchStart(b *testing.B) *benchSession {
	b.Helper()
	s, err := cas.Open(b.TempDir(), cas.Options{})
	if err != nil {
		b.Fatal(err)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ss := &benchSession{in: inW, out: bufio.NewReaderSize(outR, 1<<16), enc: json.NewEncoder(inW), done: make(chan struct{})}
	go func() {
		_, _ = Serve(context.Background(), s, inR, outW)
		_ = outW.Close()
		close(ss.done)
	}()
	if _, err := ss.out.ReadBytes('\n'); err != nil {
		b.Fatal(err)
	}
	return ss
}

func (s *benchSession) call(b *testing.B, rq Request, body []byte) Response {
	s.next++
	rq.ID = s.next
	_ = s.enc.Encode(rq)
	if rq.BodySize > 0 {
		_ = s.enc.Encode(body)
	}
	line, err := s.out.ReadBytes('\n')
	if err != nil {
		b.Fatal(err)
	}
	var r Response
	if err := json.Unmarshal(line, &r); err != nil || r.Err != "" {
		b.Fatalf("%v %s", err, r.Err)
	}
	return r
}

func (s *benchSession) stop() {
	s.next++
	_ = s.enc.Encode(Request{ID: s.next, Command: "close"})
	_, _ = s.out.ReadBytes('\n')
	_ = s.in.Close()
	<-s.done
}

func BenchmarkGetHit(b *testing.B) {
	for _, n := range []int{4 << 10, 64 << 10, 1 << 20} {
		b.Run(sizeName(n), func(b *testing.B) {
			ss := benchStart(b)
			defer ss.stop()
			body := make([]byte, n)
			_, _ = rand.Read(body)
			act := sum([]byte("action"))
			ss.call(b, Request{Command: "put", ActionID: act, OutputID: sum(body), BodySize: int64(n)}, body)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if r := ss.call(b, Request{Command: "get", ActionID: act}, nil); r.Miss {
					b.Fatal("miss")
				}
			}
		})
	}
}

func BenchmarkPutRoundTrip(b *testing.B) {
	for _, n := range []int{4 << 10, 64 << 10, 1 << 20} {
		b.Run(sizeName(n), func(b *testing.B) {
			ss := benchStart(b)
			defer ss.stop()
			body := make([]byte, n)
			_, _ = rand.Read(body)
			b.SetBytes(int64(n))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				binary.BigEndian.PutUint64(body, uint64(i))
				act := sum(body[:8])
				ss.call(b, Request{Command: "put", ActionID: act, OutputID: sum(body), BodySize: int64(n)}, body)
			}
		})
	}
}

func sizeName(n int) string {
	switch {
	case n >= 1<<20:
		return "1MB"
	case n >= 64<<10:
		return "64KB"
	}
	return "4KB"
}

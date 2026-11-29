package gocacheprog

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/inorbithr/ahto/src/cas"
)

func sum(b []byte) []byte { s := sha256.Sum256(b); return s[:] }

// session is what the go command does: it starts the helper, reads the first line and then
// sends requests.
type session struct {
	t    *testing.T
	in   *io.PipeWriter
	out  *bufio.Reader
	enc  *json.Encoder
	next int64
	done chan Stats
}

func start(t *testing.T, s *cas.Store) *session {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ss := &session{t: t, in: inW, out: bufio.NewReader(outR), enc: json.NewEncoder(inW), done: make(chan Stats, 1)}
	go func() {
		st, err := Serve(context.Background(), s, inR, outW)
		if err != nil {
			t.Errorf("serve: %v", err)
		}
		_ = outW.Close()
		ss.done <- st
	}()
	first := ss.read()
	if first.ID != 0 || strings.Join(first.KnownCommands, ",") != "get,put,close" {
		t.Fatalf("first response %+v", first)
	}
	return ss
}

func (s *session) read() Response {
	s.t.Helper()
	var r Response
	line, err := s.out.ReadBytes('\n')
	if err != nil {
		s.t.Fatalf("read: %v", err)
	}
	if err := json.Unmarshal(line, &r); err != nil {
		s.t.Fatalf("response %q: %v", line, err)
	}
	return r
}

func (s *session) call(rq Request, body []byte) Response {
	s.t.Helper()
	s.next++
	rq.ID = s.next
	_ = s.enc.Encode(rq)
	if rq.BodySize > 0 {
		_, _ = io.WriteString(s.in, "\n") // go writes an empty line before a body
		_ = s.enc.Encode(body)            // []byte encodes as a base64 string
	}
	r := s.read()
	if r.ID != rq.ID {
		s.t.Fatalf("response id %d, want %d", r.ID, rq.ID)
	}
	return r
}

func (s *session) put(action, body []byte) Response {
	return s.call(Request{Command: "put", ActionID: action, OutputID: sum(body), BodySize: int64(len(body))}, body)
}

func (s *session) get(action []byte) Response {
	return s.call(Request{Command: "get", ActionID: action}, nil)
}

func (s *session) close() Stats {
	s.t.Helper()
	if r := s.call(Request{Command: "close"}, nil); r.Err != "" {
		s.t.Fatalf("close: %s", r.Err)
	}
	_ = s.in.Close()
	return <-s.done
}

func newStore(t *testing.T, dir string, max int64) *cas.Store {
	t.Helper()
	s, err := cas.Open(dir, cas.Options{MaxBytes: max})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// A put goes through the protocol, and a get from a second session on the same directory
// returns the same output and a file with the same bytes.
func TestRoundTrip(t *testing.T) {
	dir := t.TempDir()
	body, act := []byte("compiled object"), sum([]byte("action"))
	a := start(t, newStore(t, dir, 0))
	if r := a.put(act, body); r.Err != "" || r.DiskPath == "" {
		t.Fatalf("put: %+v", r)
	}
	if st := a.close(); st.Puts != 1 || st.PutErrors != 0 {
		t.Fatalf("stats %+v", st)
	}
	b := start(t, newStore(t, dir, 0))
	r := b.get(act)
	if r.Miss || r.Err != "" || r.Size != int64(len(body)) || !bytes.Equal(r.OutputID, sum(body)) {
		t.Fatalf("get: %+v", r)
	}
	if got, _ := os.ReadFile(r.DiskPath); !bytes.Equal(got, body) {
		t.Fatalf("body %q", got)
	}
	if st := b.close(); st.Hits != 1 || st.Misses != 0 {
		t.Fatalf("stats %+v", st)
	}
}

func TestMissForUnknownAction(t *testing.T) {
	a := start(t, newStore(t, t.TempDir(), 0))
	if r := a.get(sum([]byte("never"))); !r.Miss {
		t.Fatalf("got %+v", r)
	}
	if r := a.get([]byte("short")); !r.Miss {
		t.Fatalf("a malformed id was not a miss: %+v", r)
	}
	if st := a.close(); st.Misses != 2 {
		t.Fatalf("stats %+v", st)
	}
}

// A blob changed on disk is a miss, never a wrong answer; go rebuilds it and puts it again.
func TestTamperedBodyIsAMissAndRebuilt(t *testing.T) {
	dir := t.TempDir()
	body, act := []byte("good object"), sum([]byte("action"))
	a := start(t, newStore(t, dir, 0))
	r := a.put(act, body)
	if r.Err != "" {
		t.Fatal(r.Err)
	}
	a.close()
	if err := os.WriteFile(r.DiskPath, []byte("evil object"), 0o644); err != nil {
		t.Fatal(err)
	}
	b := start(t, newStore(t, dir, 0))
	if g := b.get(act); !g.Miss {
		t.Fatalf("tampered blob was served: %+v", g)
	}
	if p := b.put(act, body); p.Err != "" {
		t.Fatalf("rebuild: %+v", p)
	}
	if g := b.get(act); g.Miss || g.Err != "" {
		t.Fatalf("after rebuild: %+v", g)
	}
	if st := b.close(); st.Store.Corrupt != 1 {
		t.Fatalf("stats %+v", st)
	}
}

// An OutputID that is not the hash of the body is refused and nothing is stored.
func TestPutRejectsWrongOutputID(t *testing.T) {
	s := newStore(t, t.TempDir(), 0)
	a := start(t, s)
	body, act := []byte("object"), sum([]byte("action"))
	r := a.call(Request{Command: "put", ActionID: act, OutputID: sum([]byte("other")), BodySize: int64(len(body))}, body)
	if r.Err == "" {
		t.Fatalf("accepted a wrong OutputID: %+v", r)
	}
	if g := a.get(act); !g.Miss {
		t.Fatalf("a refused put left a binding: %+v", g)
	}
	if r := a.call(Request{Command: "put", ActionID: []byte("x"), OutputID: sum(body), BodySize: int64(len(body))}, body); r.Err == "" {
		t.Fatal("accepted a short action id")
	}
	if st := a.close(); st.PutErrors != 2 || st.Store.Blobs != 0 {
		t.Fatalf("stats %+v", st)
	}
}

// The first output bound to an action stays: a second put of another output is answered
// with its own file, counted as a conflict, and a get still returns the first.
func TestFirstBindingWins(t *testing.T) {
	a := start(t, newStore(t, t.TempDir(), 0))
	act := sum([]byte("action"))
	first, second := []byte("first output"), []byte("second output")
	if r := a.put(act, first); r.Err != "" {
		t.Fatal(r.Err)
	}
	r := a.put(act, second)
	if r.Err != "" {
		t.Fatalf("conflicting put: %+v", r)
	}
	if got, _ := os.ReadFile(r.DiskPath); !bytes.Equal(got, second) {
		t.Fatalf("the conflicting put got %q", got)
	}
	if g := a.get(act); !bytes.Equal(g.OutputID, sum(first)) {
		t.Fatalf("get returned the second binding: %+v", g)
	}
	if st := a.close(); st.Conflicts != 1 {
		t.Fatalf("stats %+v", st)
	}
}

// An empty output has no body line in the protocol.
func TestEmptyOutput(t *testing.T) {
	a := start(t, newStore(t, t.TempDir(), 0))
	act := sum([]byte("empty"))
	if r := a.call(Request{Command: "put", ActionID: act, OutputID: sum(nil)}, nil); r.Err != "" || r.DiskPath == "" {
		t.Fatalf("put: %+v", r)
	}
	if g := a.get(act); g.Miss || g.Size != 0 {
		t.Fatalf("get: %+v", g)
	}
	a.close()
}

// Files handed to go stay until close, whatever the cap says; after close the cap holds.
func TestFilesStayUntilClose(t *testing.T) {
	s := newStore(t, t.TempDir(), 150) // one 100-byte blob fits, two do not
	a := start(t, s)
	var paths []string
	for i := byte(0); i < 4; i++ {
		body := bytes.Repeat([]byte{'a' + i}, 100)
		r := a.put(sum([]byte{i}), body)
		if r.Err != "" {
			t.Fatal(r.Err)
		}
		paths = append(paths, r.DiskPath)
	}
	for i, p := range paths {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("file %d went before close: %v", i, err)
		}
	}
	a.close()
	if st := s.Stats(); st.Bytes > 150 {
		t.Fatalf("over the cap after close: %+v", st)
	}
}

func TestUnknownCommand(t *testing.T) {
	a := start(t, newStore(t, t.TempDir(), 0))
	if r := a.call(Request{Command: "frobnicate"}, nil); r.Err == "" {
		t.Fatal("no error for an unknown command")
	}
	a.close()
}

// Many requests in flight at once, answered by ID: run with -race.
func TestConcurrentRequests(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	s := newStore(t, t.TempDir(), 0)
	go func() { _, _ = Serve(context.Background(), s, inR, outW); _ = outW.Close() }()
	rd := bufio.NewReader(outR)
	if _, err := rd.ReadBytes('\n'); err != nil {
		t.Fatal(err)
	}
	const n = 64
	enc := json.NewEncoder(inW)
	go func() {
		for i := 1; i <= n; i++ {
			body := []byte(strings.Repeat("x", i))
			_ = enc.Encode(Request{ID: int64(i), Command: "put", ActionID: sum([]byte{byte(i)}), OutputID: sum(body), BodySize: int64(len(body))})
			_ = enc.Encode(body)
		}
	}()
	seen := map[int64]bool{}
	var mu sync.Mutex
	for len(seen) < n {
		line, err := rd.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		var r Response
		if err := json.Unmarshal(line, &r); err != nil || r.Err != "" {
			t.Fatalf("%q %v", line, err)
		}
		mu.Lock()
		seen[r.ID] = true
		mu.Unlock()
	}
	_ = enc.Encode(Request{ID: n + 1, Command: "close"})
	if _, err := rd.ReadBytes('\n'); err != nil {
		t.Fatal(err)
	}
}

// A line that is not JSON ends the session with an error.
func TestProtocolErrorEndsSession(t *testing.T) {
	var out bytes.Buffer
	_, err := Serve(t.Context(), newStore(t, t.TempDir(), 0), strings.NewReader("not json\n"), &out)
	if err == nil {
		t.Fatal("no error")
	}
}

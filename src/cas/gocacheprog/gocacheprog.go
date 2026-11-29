// Package gocacheprog serves Go's GOCACHEPROG protocol (cmd/go/internal/cacheprog) on a
// cas.Store. The go command writes one JSON request per line to the program's stdin and
// reads one JSON response per line from its stdout; a put with a body is followed by the
// body as a base64 JSON string on its own line. Responses may come in any order and carry
// the request ID.
//
// An action ID is the key of a binding and an output ID the digest of a blob; both are
// sha256, so both fit the store's own digest form. The body of a put is hashed and must
// match its OutputID, and the store hashes again on every read, because go does not check
// the file behind DiskPath.
//
// Every file handed out stays pinned in the store until go sends close, as the protocol
// requires: DiskPath is read by go after the response, so eviction must not take it.
package gocacheprog

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"

	"github.com/inorbithr/ahto/src/cas"
	"github.com/inorbithr/ahto/src/internal/digest"
)

// Request is one line go writes.
type Request struct {
	ID       int64
	Command  string
	ActionID []byte `json:",omitempty"`
	OutputID []byte `json:",omitempty"`
	BodySize int64  `json:",omitempty"`
}

// Response is one line go reads.
type Response struct {
	ID            int64
	Err           string   `json:",omitempty"`
	KnownCommands []string `json:",omitempty"`
	Miss          bool     `json:",omitempty"`
	OutputID      []byte   `json:",omitempty"`
	Size          int64    `json:",omitempty"`
	DiskPath      string   `json:",omitempty"`
}

// Stats counts one session. The Store field is the store's own counters at the end.
type Stats struct {
	Gets      int64     `json:"gets"`
	Hits      int64     `json:"hits"`
	Misses    int64     `json:"misses"`
	Puts      int64     `json:"puts"`
	PutErrors int64     `json:"put_errors"` // puts refused: wrong OutputID, bad IDs, a write that failed
	Conflicts int64     `json:"conflicts"`  // puts whose action was already bound to another output
	Store     cas.Stats `json:"store"`
}

// Serve answers requests from in on out until go sends close or in ends. It returns the
// session's stats. A protocol error (a line that is not JSON, a body that is not base64)
// ends the session with that error, since the stream can no longer be trusted.
func Serve(ctx context.Context, s *cas.Store, in io.Reader, out io.Writer) (Stats, error) {
	h := &handler{s: s}
	enc := json.NewEncoder(out)
	bw, _ := out.(interface{ Flush() error })
	send := func(r Response) {
		h.wmu.Lock()
		defer h.wmu.Unlock()
		_ = enc.Encode(r)
		if bw != nil {
			_ = bw.Flush()
		}
	}
	h.send = send
	send(Response{KnownCommands: []string{"get", "put", "close"}})

	br := bufio.NewReaderSize(in, 1<<20)
	var wg sync.WaitGroup
	var protoErr error
	for {
		var rq Request
		if err := readJSON(br, &rq); err != nil {
			if !errors.Is(err, io.EOF) {
				protoErr = fmt.Errorf("gocacheprog: decode request: %w", err)
			}
			break
		}
		var body []byte
		if rq.Command == "put" && rq.BodySize > 0 {
			var err error
			if body, err = readBody(br, rq.BodySize); err != nil { // the base64 string on the next line
				protoErr = fmt.Errorf("gocacheprog: decode body: %w", err)
				break
			}
		}
		if rq.Command == "close" {
			wg.Wait()
			h.releaseAll()
			send(Response{ID: rq.ID})
			break
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			h.handle(ctx, rq, body)
		}()
	}
	wg.Wait()
	h.releaseAll()
	st := Stats{
		Gets: h.gets.Load(), Hits: h.hits.Load(), Misses: h.misses.Load(),
		Puts: h.puts.Load(), PutErrors: h.putErrors.Load(), Conflicts: h.conflicts.Load(),
		Store: s.Stats(),
	}
	return st, protoErr
}

type handler struct {
	s    *cas.Store
	send func(Response)
	wmu  sync.Mutex

	pmu      sync.Mutex
	releases []func()

	gets, hits, misses, puts, putErrors, conflicts atomic.Int64
}

func (h *handler) hold(release func()) {
	h.pmu.Lock()
	h.releases = append(h.releases, release)
	h.pmu.Unlock()
}

func (h *handler) releaseAll() {
	h.pmu.Lock()
	rs := h.releases
	h.releases = nil
	h.pmu.Unlock()
	for _, r := range rs {
		r()
	}
}

func (h *handler) handle(ctx context.Context, rq Request, body []byte) {
	switch rq.Command {
	case "get":
		h.get(ctx, rq)
	case "put":
		h.put(ctx, rq, body)
	default:
		h.send(Response{ID: rq.ID, Err: fmt.Sprintf("unknown command %q", rq.Command)})
	}
}

func (h *handler) get(ctx context.Context, rq Request) {
	h.gets.Add(1)
	miss := func() {
		h.misses.Add(1)
		h.send(Response{ID: rq.ID, Miss: true})
	}
	if len(rq.ActionID) != digest.Full {
		miss()
		return
	}
	d, err := h.s.Lookup(ctx, hex.EncodeToString(rq.ActionID))
	if err != nil {
		miss()
		return
	}
	// A blob that is gone, or that fails its hash, is a miss: go rebuilds and puts it again.
	path, size, release, err := h.s.PathPinned(ctx, d)
	if err != nil {
		miss()
		return
	}
	out, err := hex.DecodeString(d)
	if err != nil {
		release()
		miss()
		return
	}
	h.hold(release)
	h.hits.Add(1)
	h.send(Response{ID: rq.ID, OutputID: out, Size: size, DiskPath: path})
}

func (h *handler) put(ctx context.Context, rq Request, body []byte) {
	h.puts.Add(1)
	fail := func(format string, a ...any) {
		h.putErrors.Add(1)
		h.send(Response{ID: rq.ID, Err: fmt.Sprintf(format, a...)})
	}
	if len(rq.ActionID) != digest.Full || len(rq.OutputID) != digest.Full {
		fail("action and output ids must be %d bytes", digest.Full)
		return
	}
	if int64(len(body)) != rq.BodySize {
		fail("body is %d bytes, request says %d", len(body), rq.BodySize)
		return
	}
	want := hex.EncodeToString(rq.OutputID)
	// The store checks the body against want as it writes, and refuses a body that hashes to
	// something else before anything is stored.
	d, _, release, err := h.s.PutPinned(ctx, want, bytes.NewReader(body))
	if err != nil {
		fail("put: %v", err)
		return
	}
	if err := h.s.Bind(ctx, hex.EncodeToString(rq.ActionID), d); err != nil {
		if !errors.Is(err, cas.ErrConflict) {
			release()
			fail("bind: %v", err)
			return
		}
		// First binding wins and is never overwritten. This go still gets the blob it
		// built, so its own build goes on; later gets see the first binding.
		h.conflicts.Add(1)
	}
	path := h.s.File(d) // just written and pinned: no second read to check it
	h.hold(release)
	h.send(Response{ID: rq.ID, DiskPath: path})
}

// readLine returns the next non-blank line; io.EOF only when no line is left.
func readLine(br *bufio.Reader) ([]byte, error) {
	for {
		line, err := br.ReadBytes('\n')
		if t := bytes.TrimSpace(line); len(t) > 0 {
			return t, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

func readJSON(br *bufio.Reader, v any) error {
	line, err := readLine(br)
	if err != nil {
		return err
	}
	return json.Unmarshal(line, v)
}

// readBody reads the base64 JSON string of a put of n bytes. go writes it with no escapes,
// so it is read into one buffer sized for it and decoded in place: no scan by the JSON
// decoder and no second copy of a megabyte. A string with an escape goes through the JSON
// decoder.
func readBody(br *bufio.Reader, n int64) ([]byte, error) {
	for { // go ends each request with an empty line before the body
		c, err := br.Peek(1)
		if err != nil || (c[0] != '\n' && c[0] != '\r') {
			break
		}
		_, _ = br.Discard(1)
	}
	line := make([]byte, 0, base64.StdEncoding.EncodedLen(int(min(n, 1<<30)))+4)
	for {
		chunk, err := br.ReadSlice('\n')
		line = append(line, chunk...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		break
	}
	line = bytes.TrimSpace(line)
	if len(line) < 2 || line[0] != '"' || line[len(line)-1] != '"' || bytes.IndexByte(line, '\\') >= 0 {
		var body []byte
		return body, json.Unmarshal(line, &body)
	}
	src := line[1 : len(line)-1]
	m, err := base64.StdEncoding.Decode(src, src)
	return src[:m], err
}

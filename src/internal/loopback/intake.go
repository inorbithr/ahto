package loopback

import (
	"errors"
	"io"
	"net/http"
	"slices"
)

// ErrTooLarge is what Intake.Append answers for a body over the limit.
var ErrTooLarge = errors.New("too large")

// Intake is the guard and the bounded body read that every loopback route taking a post
// shares: the agent tap's hooks and transcripts and the OTLP receiver. A route keeps its
// own parsing, its own limit and its own refusal texts.
type Intake struct {
	Method string // the one method taken; "" leaves it to the caller's mux
	Page   bool   // refuse a request with an Origin header, which a web page sends
	Local  bool   // refuse a Host that is not this machine (DNS rebinding)
	Limit  int    // the most of a body taken; a longer one is refused with 413
	Say    Say    // what a refusal says
}

// Say is the text of each refusal, so a route keeps the words its clients already match.
type Say struct {
	Method     string // 405
	Page       string // 403 for an Origin header
	Host       string // 403 for a Host that is not loopback
	Large      string // 413 for a declared length over Limit
	Unreadable string // 413 or 400 for a body that could not be read
}

// Guard refuses a request by its head, and answers whether it may go on: 405 for a wrong
// method, 403 for an Origin header or a Host that is not loopback. It allocates nothing.
func (in Intake) Guard(w http.ResponseWriter, req *http.Request) bool {
	switch {
	case in.Method != "" && req.Method != in.Method:
		w.Header().Set("Allow", in.Method)
		http.Error(w, in.Say.Method, http.StatusMethodNotAllowed)
	case in.Page && req.Header.Get("Origin") != "":
		http.Error(w, in.Say.Page, http.StatusForbidden)
	case in.Local && !Addr(req.Host):
		http.Error(w, in.Say.Host, http.StatusForbidden)
	default:
		return true
	}
	return false
}

// Admit is Guard and then a 413 for a declared length over Limit. It allocates nothing
// when it admits.
func (in Intake) Admit(w http.ResponseWriter, req *http.Request) bool {
	if !in.Guard(w, req) {
		return false
	}
	if int64(in.Limit) < req.ContentLength {
		http.Error(w, in.Say.Large, http.StatusRequestEntityTooLarge)
		return false
	}
	return true
}

// Body is Admit and then the body appended to buf (from its start), answering false after
// a refusal: 413 over Limit, with or without a declared length, else 400 for a read that
// failed. Pass a pooled buf to read without allocating.
func (in Intake) Body(w http.ResponseWriter, req *http.Request, buf []byte) ([]byte, bool) {
	if !in.Admit(w, req) {
		return buf, false
	}
	buf, err := in.Append(buf[:0], req.Body)
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, ErrTooLarge) {
			code = http.StatusRequestEntityTooLarge
		}
		http.Error(w, in.Say.Unreadable, code)
		return buf, false
	}
	return buf, true
}

// Append reads r to its end onto buf and answers ErrTooLarge once more than Limit bytes
// have come, whatever length r declared. It reads into buf's spare room and grows it by
// at most the room Limit leaves, so a warm buffer costs no allocation.
func (in Intake) Append(buf []byte, r io.Reader) ([]byte, error) {
	start := len(buf)
	for {
		if len(buf) == cap(buf) {
			buf = slices.Grow(buf, min(max(cap(buf), 4<<10), in.Limit+1+start-len(buf)))
		}
		n, err := r.Read(buf[len(buf):cap(buf)])
		if buf = buf[:len(buf)+n]; len(buf)-start > in.Limit {
			return buf, ErrTooLarge
		}
		if err == io.EOF {
			return buf, nil
		}
		if err != nil {
			return buf, err
		}
	}
}

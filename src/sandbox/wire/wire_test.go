package wire

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	in := Event{Seq: 3, Type: EvStdout, TimeNS: 7, Data: []byte("hi\n\x00")}
	if err := Write(&buf, in); err != nil {
		t.Fatal(err)
	}
	if err := Write(&buf, Request{Op: OpExec, Argv: []string{"git"}, Env: []string{}}); err != nil {
		t.Fatal(err)
	}
	r := NewReader(&buf)
	var out Event
	if err := Read(r, &out); err != nil {
		t.Fatal(err)
	}
	if out.Seq != 3 || out.Type != EvStdout || !bytes.Equal(out.Data, in.Data) {
		t.Errorf("got %+v", out)
	}
	var req Request
	if err := Read(r, &req); err != nil || req.Op != OpExec || req.Argv[0] != "git" {
		t.Errorf("got %+v, %v", req, err)
	}
	if err := Read(r, &req); !errors.Is(err, io.EOF) {
		t.Errorf("at the end: %v, want EOF", err)
	}
}

func TestReadBoundsLine(t *testing.T) {
	long := `{"op":"` + strings.Repeat("a", MaxLine) + `"}` + "\n"
	var req Request
	if err := Read(NewReader(strings.NewReader(long)), &req); !errors.Is(err, ErrLineTooLong) {
		t.Errorf("a line over MaxLine: %v", err)
	}
	if err := Write(io.Discard, Request{Op: strings.Repeat("a", MaxLine)}); !errors.Is(err, ErrLineTooLong) {
		t.Errorf("writing a line over MaxLine: %v", err)
	}
}

func TestReadRefuses(t *testing.T) {
	for name, in := range map[string]string{
		"unknown field": `{"op":"ping","shell":true}` + "\n",
		"not json":      "hello\n",
		"cut short":     `{"op":"ping"`,
	} {
		var req Request
		if err := Read(NewReader(strings.NewReader(in)), &req); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

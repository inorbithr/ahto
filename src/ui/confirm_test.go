package ui

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestAsk(t *testing.T) {
	for in, want := range map[string]bool{"y\n": true, "YES\n": true, " yes \n": true, "n\n": false, "\n": false, "": false, "maybe\n": false} {
		var out bytes.Buffer
		if got := Ask(strings.NewReader(in), &out, "Run?"); got != want {
			t.Errorf("Ask(%q) = %v, want %v", in, got, want)
		}
		if out.String() != "Run? [y/N] " {
			t.Errorf("prompt = %q", out.String())
		}
	}
}

func TestConfirmNeedsTerminal(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close(); _ = w.Close() }()
	_, _ = w.WriteString("y\n")
	var out bytes.Buffer
	ok, err := Confirm(r, &out, "Run?")
	if ok || !errors.Is(err, ErrNoTerminal) || out.Len() != 0 {
		t.Fatalf("pipe: ok=%v err=%v out=%q; want refused, nothing written", ok, err, out.String())
	}
}

func TestConfirmDevNull(t *testing.T) {
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Skip(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := Confirm(f, &bytes.Buffer{}, "Run?"); !errors.Is(err, ErrNoTerminal) {
		t.Fatalf("/dev/null: %v, want ErrNoTerminal", err)
	}
}

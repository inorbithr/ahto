package agenttap

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"
)

// fixtureBodies lists every JSON body in the recorded fixtures: the data lines of the
// streams and the lines of the transcripts.
func fixtureBodies(tb testing.TB) [][]byte {
	tb.Helper()
	var out [][]byte
	for _, name := range []string{"anthropic.sse", "chat.sse", "responses.sse", "transcript-claude.jsonl", "transcript-codex.jsonl"} {
		b, err := os.ReadFile("testdata/" + name)
		if err != nil {
			tb.Fatal(err)
		}
		for _, line := range bytes.Split(b, []byte("\n")) {
			line = bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
			if len(line) > 0 && line[0] != '[' && json.Valid(line) {
				out = append(out, line)
			}
		}
	}
	return out
}

// FuzzSkipValue: on valid JSON the scanner ends where encoding/json says the value ends
// and walks the same members and elements; on anything else it stays inside the input
// and every walk ends. json.go only claims to find a value's end, not to reject bad input.
func FuzzSkipValue(f *testing.F) {
	bodies := fixtureBodies(f)
	for _, b := range bodies {
		f.Add(b)
	}
	if len(bodies) > 0 {
		whole := bodies[0]
		for n := range min(len(whole), 300) {
			f.Add(whole[:n])
		}
		f.Add([]byte(requestBody(2)))
	}
	for _, s := range []string{
		` { "a" : [1, {"b":null}] , "c\"d":"e" } `, `[1,"x",true,{},[]]`, `{"a":1e5,"b":-0.5}`,
		``, ` `, " \t\r\n", `1`, `-0.5e+3`, `true`, `false`, `null`, ` null `, `nul`, `tru`, `01`, `1.`, `-`,
		`"a\"b"`, `"a\\\\"`, `"a\\\"`, `"\\"`, `"é"`, `"😀"`, `"\ud83d"`, `"\ude00\ud83d"`, `"\u12"`, `"\uzzzz"`, `"\x"`, `"abc`,
		`{}`, `[]`, `{"a":1}`, `{"a":1,"a":2}`, `{"a" 1}`, `{"a":}`, `{,}`, `[1,]`, `[,1]`, `{"a":1`, `[1,2`, `{]`, `[}`, `]`, `}`, `,`, `:`,
		`{"k\"ey":"v"}`, `[{"a":[{"b":[]}]}]`, `{"a":"}"}`, `["]"]`, "\x00", "\xff\xfe",
		strings.Repeat("[", 1000) + strings.Repeat("]", 1000),
		strings.Repeat("{\"a\":", 1000) + "1" + strings.Repeat("}", 1000),
		strings.Repeat("[", 1000),
		`"` + strings.Repeat("x", 70<<10) + `"`,
		`"` + strings.Repeat(`\"`, 40<<10) + `"`,
		`["` + strings.Repeat("y", 70<<10) + `",1]`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		end := skipValue(b, 0)
		if end < -1 || end > len(b) || end == 0 {
			t.Fatalf("skipValue(%.80q) = %d of %d", b, end, len(b))
		}
		if !json.Valid(b) {
			walkBounded(t, b)
			return
		}
		if want := len(bytes.TrimRight(b, " \t\r\n")); end != want {
			t.Fatalf("skipValue(%.80q) = %d, want %d", b, end, want)
		}
		i := skipWS(b, 0)
		if b[i] != '{' && b[i] != '[' {
			return
		}
		var got []string
		if b[i] == '{' {
			m, _ := object(b)
			for k, v, ok := m.next(); ok; k, v, ok = m.next() {
				got = append(got, string(k), compact(t, v))
			}
			if m.bad {
				t.Fatalf("object(%.80q) went bad", b)
			}
		} else {
			e, _ := array(b)
			for v, ok := e.next(); ok; v, ok = e.next() {
				got = append(got, compact(t, v))
			}
			if e.bad {
				t.Fatalf("array(%.80q) went bad", b)
			}
		}
		if want := walkJSON(t, b); !reflect.DeepEqual(got, want) {
			t.Fatalf("walk(%.80q):\n got %.200q\nwant %.200q", b, got, want)
		}
	})
}

// walkBounded walks b as an object and as an array: each step takes bytes, so a walk ends
// within len(b)+1 steps, and every slice it returns lies inside b.
func walkBounded(t *testing.T, b []byte) {
	t.Helper()
	inside := func(s []byte) {
		if len(s) > len(b) {
			t.Fatalf("a slice of %d bytes from %d", len(s), len(b))
		}
	}
	steps := 0
	if m, ok := object(b); ok {
		for k, v, ok := m.next(); ok; k, v, ok = m.next() {
			inside(k)
			inside(v)
			if steps++; steps > len(b)+1 {
				t.Fatalf("object(%.80q) does not end", b)
			}
		}
	}
	steps = 0
	if e, ok := array(b); ok {
		for v, ok := e.next(); ok; v, ok = e.next() {
			inside(v)
			if steps++; steps > len(b)+1 {
				t.Fatalf("array(%.80q) does not end", b)
			}
		}
	}
}

// compact is v with its insignificant space removed; it fails the test when v is not one
// valid JSON value.
func compact(t *testing.T, v []byte) string {
	t.Helper()
	var b bytes.Buffer
	if err := json.Compact(&b, v); err != nil {
		t.Fatalf("value %q: %v", v, err)
	}
	return b.String()
}

// walkJSON lists v's members (raw key, compact value) or elements (compact value) with
// encoding/json. A key is listed as written between its quotes.
func walkJSON(t *testing.T, v []byte) []string {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(v))
	tok, err := dec.Token()
	if err != nil {
		t.Fatal(err)
	}
	isObject := tok == json.Delim('{')
	var out []string
	for dec.More() {
		if isObject {
			// The key's raw bytes: encoding/json unescapes them, so read the key again
			// from the input at the offset the decoder reached.
			start := skipWS(v, int(dec.InputOffset()))
			if v[start] == ',' {
				start = skipWS(v, start+1)
			}
			if _, err := dec.Token(); err != nil {
				t.Fatal(err)
			}
			end := skipString(v, start)
			out = append(out, string(v[start+1:end-1]))
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			t.Fatal(err)
		}
		out = append(out, compact(t, raw))
	}
	if _, err := dec.Token(); err != nil && !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	return out
}

package agenttap

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"reflect"
	"testing"
	"unicode/utf8"
)

// seedStreams adds the recorded streams to a fuzz corpus as (format, data, cut).
func seedStreams(f *testing.F) {
	for _, s := range streams {
		b, err := os.ReadFile("testdata/" + s.file)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(uint8(s.format-1), b, uint(len(b)/2))
	}
	f.Add(uint8(0), []byte("data: {\"type\":\"error\",\"error\":{\"message\":\"x\"}}\r\n\r"), uint(3))
	f.Add(uint8(2), []byte("data: [DONE]\n\n"), uint(0))
}

// FuzzDecoder: a stream reads the same turn whole, cut in two and cut in three.
func FuzzDecoder(f *testing.F) {
	seedStreams(f)
	d := NewDecoder(FormatAnthropic)
	f.Fuzz(func(t *testing.T, format uint8, data []byte, cut uint) {
		fm := Format(format%3 + 1)
		whole := decode(d, fm, data)
		n := uint(len(data) + 1)
		a, b := int(cut%n), int(cut/n%n)
		if a > b {
			a, b = b, a
		}
		if got := decode(d, fm, data[:a], data[a:]); !reflect.DeepEqual(got, whole) {
			t.Fatalf("cut at %d:\n got %+v\nwant %+v", a, got, whole)
		}
		if got := decode(d, fm, data[:a], data[a:b], data[b:]); !reflect.DeepEqual(got, whole) {
			t.Fatalf("cut at %d and %d:\n got %+v\nwant %+v", a, b, got, whole)
		}
		if got := decode(NewDecoder(fm), fm, data); !reflect.DeepEqual(got, whole) {
			t.Fatalf("a reused decoder read\n %+v\na new one\n %+v", whole, got)
		}
	})
}

// FuzzBody: a whole reply is read or counted as dropped, never both.
func FuzzBody(f *testing.F) {
	f.Add(uint8(2), []byte(`{"model":"gpt-4o","choices":[{"message":{"content":"hi"},"finish_reason":"stop"}]}`))
	f.Add(uint8(0), []byte(`{"type":"message","model":"claude","content":[{"type":"tool_use","id":"t","name":"mcp__a__b","input":{}}],"stop_reason":"tool_use"}`))
	f.Add(uint8(1), []byte(`{"object":"response","status":"completed","output":[]}`))
	f.Add(uint8(1), []byte(`{"error":{"message":"x"}}`))
	d := NewDecoder(FormatChat)
	f.Fuzz(func(t *testing.T, format uint8, data []byte) {
		fm := Format(format%3 + 1)
		d.Reset(fm)
		ok := d.Body(data)
		if ok != d.Done || (ok == (d.Dropped == 1)) || d.Bytes != int64(len(data)) {
			t.Fatalf("Body = %v with Done %v, Dropped %d, Bytes %d", ok, d.Done, d.Dropped, d.Bytes)
		}
		got := view(&d.Turn)
		fresh := NewDecoder(fm)
		fresh.Body(data)
		if want := view(&fresh.Turn); !reflect.DeepEqual(got, want) {
			t.Fatalf("a reused decoder read\n %+v\na new one\n %+v", got, want)
		}
	})
}

// FuzzReadRequest: a reused Request reads what a new one reads.
func FuzzReadRequest(f *testing.F) {
	f.Add([]byte(requestBody(3)))
	f.Add([]byte(`{"model":"gpt-5","input":"hi","instructions":"x","tools":[{"type":"mcp","server_label":"a"},{"type":"web_search"}]}`))
	f.Add([]byte(`{"model":"grok-4","messages":[{"role":"system","content":"x"},{"role":"user","content":"y"}],"tools":[{"type":"function","function":{"name":"f"}}]}`))
	big := []byte(requestBody(300))
	var r Request
	f.Fuzz(func(t *testing.T, data []byte) {
		r.Read(big)
		ok := r.Read(data)
		var fresh Request
		if okFresh := fresh.Read(data); ok != okFresh {
			t.Fatalf("Read = %v on a reused Request, %v on a new one", ok, okFresh)
		}
		if got, want := viewRequest(&r), viewRequest(&fresh); !reflect.DeepEqual(got, want) {
			t.Fatalf("a reused Request read\n %+v\na new one\n %+v", got, want)
		}
		if len(r.Tools) > maxTools {
			t.Fatalf("%d tools kept", len(r.Tools))
		}
	})
}

// FuzzString: strLen and appendString read every string encoding/json writes the way
// encoding/json reads it back.
func FuzzString(f *testing.F) {
	for _, s := range []string{"", "a", "é\u2028<>&", "\x00\x1f\"\\/", "\U0001F600", "\xff\xfe"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		v, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		checkString(t, v)
	})
}

// FuzzRawString: any JSON string as written, escapes as the writer chose, reads the way
// encoding/json reads it.
func FuzzRawString(f *testing.F) {
	for _, s := range []string{`""`, `"\u00e9t\u00e9"`, `"\ud83d\ude00"`, `"\ud83d"`, `"\/\b\f\n\r\t"`, `"é"`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, v []byte) {
		if !utf8.Valid(v) || len(v) < 2 || v[0] != '"' || v[len(v)-1] != '"' || skipString(v, 0) != len(v) {
			return
		}
		var s string
		if json.Unmarshal(v, &s) != nil {
			return
		}
		checkString(t, v)
	})
}

// FuzzWalk: the walkers read every valid object or array the way encoding/json does: the
// same members and elements, in order, and never call it bad.
func FuzzWalk(f *testing.F) {
	for _, s := range []string{`{}`, `[]`, ` { "a" : [1, {"b":null}] , "c\"d":"e" } `, `[1,"x",true,{},[]]`, `{"a":1e5,"b":-0.5}`} {
		f.Add([]byte(s))
	}
	f.Add([]byte(requestBody(2)))
	f.Fuzz(func(t *testing.T, v []byte) {
		if !json.Valid(v) {
			return
		}
		i := skipWS(v, 0)
		if skipValue(v, i) != len(bytes.TrimRight(v, " \t\r\n")) {
			t.Fatalf("skipValue(%q) = %d", v, skipValue(v, i))
		}
		var got []string
		switch v[i] {
		case '{':
			m, _ := object(v)
			for {
				k, val, ok := m.next()
				if !ok {
					break
				}
				got = append(got, string(k), compact(t, val))
			}
			if m.bad {
				t.Fatalf("object(%q) went bad", v)
			}
		case '[':
			e, _ := array(v)
			for {
				val, ok := e.next()
				if !ok {
					break
				}
				got = append(got, compact(t, val))
			}
			if e.bad {
				t.Fatalf("array(%q) went bad", v)
			}
		default:
			return
		}
		if want := walkJSON(t, v); !reflect.DeepEqual(got, want) {
			t.Fatalf("walk(%q):\n got %q\nwant %q", v, got, want)
		}
	})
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

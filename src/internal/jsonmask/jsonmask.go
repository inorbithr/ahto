// Package jsonmask masks the values of secret-looking keys in JSON: the MCP call log and
// the agent tap keep what an agent sent with its keys and tokens hidden.
package jsonmask

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"

	"github.com/inorbithr/ahto/sdk/go/probe"
)

// Masked is what stands in for a masked value.
const Masked = "[masked]"

// Mask rewrites one JSON value compactly, in its own key order, with the value of every
// object key that probe.Secret matches replaced by Masked. It fails on anything but one
// whole JSON value.
func Mask(raw []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out bytes.Buffer
	type frame struct {
		obj, key bool // key: the next token of the object is a key
		n        int
	}
	var stack []frame
	str := func(s string) {
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(s)
		out.Write(bytes.TrimRight(b.Bytes(), "\n"))
	}
	// before writes the comma before an array element.
	before := func() {
		if k := len(stack) - 1; k >= 0 && !stack[k].obj {
			if stack[k].n > 0 {
				out.WriteByte(',')
			}
			stack[k].n++
		}
	}
	// after marks the end of an object member's value.
	after := func() {
		if k := len(stack) - 1; k >= 0 && stack[k].obj {
			stack[k].key = true
		}
	}
	for {
		t, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if len(stack) == 0 && out.Len() > 0 {
			return nil, errors.New("more than one JSON value")
		}
		k := len(stack) - 1
		if k >= 0 && stack[k].obj && stack[k].key {
			if d, ok := t.(json.Delim); ok && d == '}' {
				out.WriteByte('}')
				stack = stack[:k]
				after()
				continue
			}
			name, _ := t.(string)
			if stack[k].n > 0 {
				out.WriteByte(',')
			}
			stack[k].n++
			str(name)
			out.WriteByte(':')
			stack[k].key = false
			if probe.Secret(name) {
				if err := skipValue(dec); err != nil {
					return nil, err
				}
				str(Masked)
				stack[k].key = true
			}
			continue
		}
		switch v := t.(type) {
		case json.Delim:
			switch v {
			case '{', '[':
				before()
				out.WriteByte(byte(v))
				stack = append(stack, frame{obj: v == '{', key: v == '{'})
			case ']':
				out.WriteByte(']')
				stack = stack[:k]
				after()
			}
		case string:
			before()
			str(v)
			after()
		case json.Number:
			before()
			out.WriteString(v.String())
			after()
		case bool:
			before()
			out.WriteString(strconv.FormatBool(v))
			after()
		case nil:
			before()
			out.WriteString("null")
			after()
		}
	}
	if len(stack) != 0 || out.Len() == 0 {
		return nil, errors.New("not one JSON value")
	}
	return out.Bytes(), nil
}

// skipValue reads one whole value from dec.
func skipValue(dec *json.Decoder) error {
	depth := 0
	for {
		t, err := dec.Token()
		if err != nil {
			return err
		}
		if d, ok := t.(json.Delim); ok {
			if d == '{' || d == '[' {
				depth++
			} else {
				depth--
			}
		}
		if depth == 0 {
			return nil
		}
	}
}

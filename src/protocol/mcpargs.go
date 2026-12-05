package protocol

import (
	"bytes"
	"context"
	"encoding/json"
)

// argSet is the JSON arguments of one tools/call, decoded at most once and shared by every
// step that reads or edits them: aliasRepo, scopeRepo, the direct built-ins' forward and the
// size options of call. A step that changes an argument sets it on the map; the bytes are
// encoded again once, when a later step or the handler needs them (bytes).
type argSet struct {
	raw json.RawMessage
	m   map[string]json.RawMessage
	// err is why raw is not a JSON object; nil when it is one, or empty.
	err     error
	decoded bool
	// empty is set when raw holds no JSON at all (a call with no arguments).
	empty bool
	dirty bool
}

func newArgSet(raw json.RawMessage) *argSet { return &argSet{raw: raw} }

// object decodes the arguments the first time and answers the same afterwards: the keys
// of a JSON object (an empty map for null or no arguments), and false when raw is
// something else, which the tool refuses.
func (a *argSet) object() (map[string]json.RawMessage, bool) {
	if !a.decoded {
		a.decoded = true
		if len(bytes.TrimSpace(a.raw)) == 0 {
			a.empty = true
		} else {
			a.err = json.Unmarshal(a.raw, &a.m)
		}
		if a.err == nil && a.m == nil {
			a.m = map[string]json.RawMessage{}
		}
	}
	return a.m, a.err == nil
}

// set writes one argument; the arguments must be an object (object said true).
func (a *argSet) set(key string, v json.RawMessage) {
	if a.m == nil {
		a.m = map[string]json.RawMessage{}
	}
	a.m[key] = v
	a.dirty = true
}

// bytes are the arguments as JSON: raw until something was set, then the encoded map.
func (a *argSet) bytes() (json.RawMessage, error) {
	if a.dirty {
		out, err := json.Marshal(a.m)
		if err != nil {
			return a.raw, err
		}
		a.raw, a.dirty = out, false
	}
	return a.raw, nil
}

type argSetKey struct{}

// argsFor is the argSet of the call whose arguments are raw: the one a step before this
// carried on the context when it holds these same bytes, else a new one, which the returned
// context then carries.
func argsFor(ctx context.Context, raw json.RawMessage) (*argSet, context.Context) {
	if a, ok := ctx.Value(argSetKey{}).(*argSet); ok && sameBytes(a.raw, raw) {
		return a, ctx
	}
	a := newArgSet(raw)
	return a, context.WithValue(ctx, argSetKey{}, a)
}

// sameBytes is true when a and b are the one slice, not only equal text: a step that
// replaced the arguments leaves the argSet of the old ones behind.
func sameBytes(a, b []byte) bool {
	return len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0])
}

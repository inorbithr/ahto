package probe

import (
	"encoding/base64"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
)

const (
	// MaxDepth is how deep a hit copies nested values: a struct, map, slice or array
	// deeper than this is shown as its type and length.
	MaxDepth = 3
	// MaxBytes is about the most bytes of values one hit copies; past it a value is "[cut]".
	MaxBytes = 16 << 10
	// MaxString is the most bytes of one string copied; a longer one ends in "…".
	MaxString = 256

	maxItems = 64 // items of one slice, array or map, or fields of one struct, copied
	maxHops  = 8  // pointers and interfaces followed in a row
	maxSort  = 1024

	redacted = "[redacted]"
	cutMark  = "[cut]"
)

// secrets are the parts of a name that make a variable, field or map key redacted,
// matched without case and with any '-' or '_' inside them ignored (secret). api_key stays
// listed: the Debugger's form shows this list and a test keeps the two equal.
var secrets = []string{
	"password", "passwd", "pwd", "secret", "token", "apikey", "api_key", "authorization",
	"bearer", "cookie", "session", "private", "credential",
}

var (
	timeType  = reflect.TypeFor[time.Time]()
	errorType = reflect.TypeFor[error]()
)

// Var is one named value a hit copies. Make it with Int, Int64, Float, String, Bool, Err or Any.
type Var struct {
	name string
	kind byte
	i    int64
	f    float64
	s    string
	t    string // kindErr: the dynamic type of the error
	b    bool
	a    any
	kids []Var // kindGroup: the fields
}

const (
	kindInt byte = iota + 1
	kindFloat
	kindString
	kindBool
	kindAny
	kindErr
	kindGroup
)

// Int is the int v named name.
func Int(name string, v int) Var { return Var{name: name, kind: kindInt, i: int64(v)} }

// Int64 is the int64 v named name.
func Int64(name string, v int64) Var { return Var{name: name, kind: kindInt, i: v} }

// Float is the float64 v named name.
func Float(name string, v float64) Var { return Var{name: name, kind: kindFloat, f: v} }

// String is the string v named name.
func String(name, v string) Var { return Var{name: name, kind: kindString, s: v} }

// Bool is the bool v named name.
func Bool(name string, v bool) Var { return Var{name: name, kind: kindBool, b: v} }

// Any is any value named name: it is read by reflection, within MaxDepth, MaxString and
// the hit's MaxBytes, with the fields and map keys that look secret redacted. Its methods
// are never called, except Error on an error.
func Any(name string, v any) Var { return Var{name: name, kind: kindAny, a: v} }

// Err is the error err named name: its type and Error text, read now, so the error is not
// kept; a nil error is "nil". An Error that panics gives the text "[Error panicked]".
func Err(name string, err error) Var {
	if err == nil {
		return Var{name: name, kind: kindString, s: "nil"}
	}
	msg, ok := errorText(reflect.ValueOf(err))
	if !ok {
		msg = "[Error panicked]"
	}
	return Var{name: name, kind: kindErr, s: msg, t: reflect.TypeOf(err).String()}
}

// Ptr is what the non-nil pointer p points to, copied now and read like Any, named name; a
// nil pointer is "nil". T must hold no pointer, slice, map, interface or func (the
// rewriter checks it): then copying *p moves nothing to the heap and p does not escape,
// so a site that is off still costs no allocation.
func Ptr[T any](name string, p *T) Var {
	if p == nil {
		return Var{name: name, kind: kindString, s: "nil"}
	}
	return Any(name, *p)
}

// Ref is a pointer p named name, by type only: "nil", or its type such as "*pkg.T". It
// never reads the pointee, so p does not escape. For a pointee that holds pointers.
func Ref[T any](name string, p *T) Var {
	if p == nil {
		return Var{name: name, kind: kindString, s: "nil"}
	}
	return Var{name: name, kind: kindString, s: reflect.TypeFor[*T]().String()}
}

// Type is an interface value x named name, by dynamic type only: "nil", or the type of
// what it holds. It never reads the value, so x does not escape.
func Type(name string, x any) Var {
	if x == nil {
		return Var{name: name, kind: kindString, s: "nil"}
	}
	return Var{name: name, kind: kindString, s: reflect.TypeOf(x).String()}
}

// Func is a func value named name, by type only: "nil" when set is false, else its type.
// The caller passes f != nil as set; f itself is never kept, so it does not escape.
func Func[F any](name string, _ F, set bool) Var {
	if !set {
		return Var{name: name, kind: kindString, s: "nil"}
	}
	return Var{name: name, kind: kindString, s: reflect.TypeFor[F]().String()}
}

// Group is a struct named name, field by field: kids are typed slots made from its fields
// (Int64, String, Ref, Type, Group and so on), each named by its field. A nil struct
// pointer is "nil" (the rewriter passes isNil as p == nil and reads the fields through
// Deref). Nothing the fields point to is read, so no field value escapes; the hit copies
// the kids within MaxDepth and its byte budget, redacting fields that look secret.
func Group(name string, isNil bool, kids ...Var) Var {
	if isNil {
		return Var{name: name, kind: kindString, s: "nil"}
	}
	return Var{name: name, kind: kindGroup, kids: kids}
}

// Deref is *p, or the zero T when p is nil, so a field of a pointee can be read by an
// expression that does not panic. p is only read, so it does not escape.
func Deref[T any](p *T) T {
	var z T
	if p == nil {
		return z
	}
	return *p
}

// capture copies the values of one hit within its byte budget.
type capture struct {
	left   int
	redact func(string) bool
}

// secret says whether name looks like it holds a secret, or the probe's redact says so.
func (c *capture) secret(name string) bool {
	return Secret(name) || c.redact != nil && c.redact(name)
}

// Secret says whether a field, key or header name looks like it holds a secret: it
// contains, in any case, one of password, passwd, pwd, secret, token, apikey,
// authorization, bearer, cookie, session, private or credential, with any '-' or '_'
// inside the word ignored, so api_key, X-Api-Key and Set-Cookie count. A hit masks such
// values, and the gateway's MCP call log and agent tap mask them the same way. It does
// not allocate for an ASCII name.
func Secret(name string) bool {
	for i := range len(name) {
		if name[i] >= utf8.RuneSelf {
			name = strings.ToLower(name)
			break
		}
	}
	for _, w := range secrets {
		if containsWord(name, w) {
			return true
		}
	}
	return false
}

// containsWord reports whether the lower-case word w starts at some letter of name,
// ASCII case and any '-' or '_' after that letter ignored.
func containsWord(name, w string) bool {
	for i := range len(name) {
		k := 0
		for j := i; j < len(name) && k < len(w); j++ {
			c := name[j]
			if c == '-' || c == '_' {
				if k == 0 {
					break
				}
				continue
			}
			if 'A' <= c && c <= 'Z' {
				c += 'a' - 'A'
			}
			if c != w[k] {
				break
			}
			k++
		}
		if k == len(w) {
			return true
		}
	}
	return false
}

// value is v as an OTLP value.
func (c *capture) value(v Var) *commonpb.AnyValue { return c.valueAt(v, 0) }

// valueAt is v as an OTLP value, depth containers down.
func (c *capture) valueAt(v Var, depth int) *commonpb.AnyValue {
	if c.secret(v.name) {
		return str(redacted)
	}
	if c.left <= 0 {
		return str(cutMark)
	}
	switch v.kind {
	case kindInt:
		c.left -= 8
		return intValue(v.i)
	case kindFloat:
		c.left -= 8
		return &commonpb.AnyValue{Value: &commonpb.AnyValue_DoubleValue{DoubleValue: v.f}}
	case kindString:
		return c.text(v.s)
	case kindBool:
		c.left -= 5
		return &commonpb.AnyValue{Value: &commonpb.AnyValue_BoolValue{BoolValue: v.b}}
	case kindAny:
		return c.any(reflect.ValueOf(v.a), depth, 0)
	case kindGroup:
		if depth >= MaxDepth {
			return c.text("{…}")
		}
		return c.group(v, depth)
	case kindErr:
		c.left -= 2
		out := &commonpb.KeyValueList{}
		out.Values = append(out.Values,
			&commonpb.KeyValue{Key: "type", Value: c.text(v.t)},
			&commonpb.KeyValue{Key: "error", Value: c.text(v.s)})
		return &commonpb.AnyValue{Value: &commonpb.AnyValue_KvlistValue{KvlistValue: out}}
	}
	return str("nil")
}

// group is the fields of a struct as a list of key and value, each by its own slot.
func (c *capture) group(v Var, depth int) *commonpb.AnyValue {
	out := &commonpb.KeyValueList{}
	c.left -= 2
	for i, k := range v.kids {
		if i >= maxItems || c.left <= 0 {
			break
		}
		key := valid(k.name)
		c.left -= len(key) + 1
		out.Values = append(out.Values, &commonpb.KeyValue{Key: key, Value: c.valueAt(k, depth+1)})
	}
	return &commonpb.AnyValue{Value: &commonpb.AnyValue_KvlistValue{KvlistValue: out}}
}

// text is s cut to MaxString and to what is left of the budget.
func (c *capture) text(s string) *commonpb.AnyValue {
	n := min(MaxString, max(c.left, 0))
	if len(s) > n {
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		s = s[:n] + "…"
	}
	c.left -= len(s)
	return str(s)
}

// any reads v by its kind, never through its methods (but Error), depth containers
// down and hops pointers or interfaces in a row.
func (c *capture) any(v reflect.Value, depth, hops int) *commonpb.AnyValue {
	if c.left <= 0 {
		return str(cutMark)
	}
	if !v.IsValid() {
		return c.text("nil")
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return c.text("nil")
		}
	}
	t := v.Type()
	if t == timeType {
		if v.CanInterface() {
			return c.text(v.Interface().(time.Time).Format(time.RFC3339Nano)) //nolint:forcetypeassert // the type is time.Time
		}
		return c.text(t.String())
	}
	if v.Kind() != reflect.Interface && t.Implements(errorType) && v.CanInterface() {
		if msg, ok := errorText(v); ok {
			return c.text(msg)
		}
	}
	switch v.Kind() {
	case reflect.Bool:
		c.left -= 5
		return &commonpb.AnyValue{Value: &commonpb.AnyValue_BoolValue{BoolValue: v.Bool()}}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		c.left -= 8
		return intValue(v.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		c.left -= 8
		if u := v.Uint(); u <= math.MaxInt64 {
			return intValue(int64(u))
		}
		return str(strconv.FormatUint(v.Uint(), 10))
	case reflect.Float32, reflect.Float64:
		c.left -= 8
		return &commonpb.AnyValue{Value: &commonpb.AnyValue_DoubleValue{DoubleValue: v.Float()}}
	case reflect.Complex64, reflect.Complex128:
		return c.text(strconv.FormatComplex(v.Complex(), 'g', -1, 128))
	case reflect.String:
		return c.text(v.String())
	case reflect.Pointer, reflect.Interface:
		if hops >= maxHops {
			return c.text(t.String())
		}
		return c.any(v.Elem(), depth, hops+1)
	case reflect.Slice, reflect.Array:
		if v.Kind() == reflect.Slice && v.IsNil() {
			return c.text("nil")
		}
		if t.Elem().Kind() == reflect.Uint8 {
			return c.bytes(v)
		}
		if depth >= MaxDepth {
			return c.text(t.String() + " (" + strconv.Itoa(v.Len()) + " items)")
		}
		return c.list(v, depth)
	case reflect.Map:
		if v.IsNil() {
			return c.text("nil")
		}
		if depth >= MaxDepth {
			return c.text(t.String() + " (" + strconv.Itoa(v.Len()) + " items)")
		}
		return c.dict(v, depth)
	case reflect.Struct:
		if depth >= MaxDepth {
			return c.text(t.String())
		}
		return c.fields(v, depth)
	}
	return c.text(t.String()) // func, chan, unsafe.Pointer
}

// errorText is the message of the error v, false when Error panics.
func errorText(v reflect.Value) (msg string, ok bool) {
	defer func() {
		if recover() != nil {
			msg, ok = "", false
		}
	}()
	return v.Interface().(error).Error(), true //nolint:forcetypeassert // v implements error
}

func (c *capture) bytes(v reflect.Value) *commonpb.AnyValue {
	n := min(v.Len(), MaxString, max(c.left, 0))
	b := make([]byte, n)
	for i := range n {
		b[i] = byte(v.Index(i).Uint())
	}
	c.left -= n
	return &commonpb.AnyValue{Value: &commonpb.AnyValue_BytesValue{BytesValue: b}}
}

func (c *capture) list(v reflect.Value, depth int) *commonpb.AnyValue {
	out := &commonpb.ArrayValue{}
	c.left -= 2
	n := v.Len()
	for i := 0; i < n && i < maxItems && c.left > 0; i++ {
		out.Values = append(out.Values, c.any(v.Index(i), depth+1, 0))
	}
	if rest := n - len(out.Values); rest > 0 {
		out.Values = append(out.Values, str("[+"+strconv.Itoa(rest)+" more]"))
	}
	return &commonpb.AnyValue{Value: &commonpb.AnyValue_ArrayValue{ArrayValue: out}}
}

func (c *capture) dict(v reflect.Value, depth int) *commonpb.AnyValue {
	type entry struct {
		key string
		val reflect.Value
	}
	var es []entry
	sorted := v.Len() <= maxSort
	for it := v.MapRange(); it.Next(); {
		es = append(es, entry{keyText(it.Key()), it.Value()})
		if !sorted && len(es) == maxItems {
			break
		}
	}
	sort.Slice(es, func(i, j int) bool { return es[i].key < es[j].key })
	out := &commonpb.KeyValueList{}
	c.left -= 2
	for _, e := range es {
		if len(out.Values) == maxItems || c.left <= 0 {
			break
		}
		out.Values = append(out.Values, c.pair(e.key, e.val, depth))
	}
	if rest := v.Len() - len(out.Values); rest > 0 {
		out.Values = append(out.Values, &commonpb.KeyValue{Key: "…", Value: str("[+" + strconv.Itoa(rest) + " more]")})
	}
	return &commonpb.AnyValue{Value: &commonpb.AnyValue_KvlistValue{KvlistValue: out}}
}

func (c *capture) fields(v reflect.Value, depth int) *commonpb.AnyValue {
	t := v.Type()
	out := &commonpb.KeyValueList{}
	c.left -= 2
	for i := 0; i < t.NumField() && i < maxItems && c.left > 0; i++ {
		out.Values = append(out.Values, c.pair(t.Field(i).Name, v.Field(i), depth))
	}
	return &commonpb.AnyValue{Value: &commonpb.AnyValue_KvlistValue{KvlistValue: out}}
}

// pair is one field or map entry, redacted when its name looks secret.
func (c *capture) pair(key string, v reflect.Value, depth int) *commonpb.KeyValue {
	key = valid(key)
	c.left -= len(key) + 1
	if c.secret(key) {
		return &commonpb.KeyValue{Key: key, Value: str(redacted)}
	}
	return &commonpb.KeyValue{Key: key, Value: c.any(v, depth+1, 0)}
}

// keyText is a map key as text, read by its kind.
func keyText(k reflect.Value) string {
	switch k.Kind() {
	case reflect.String:
		s := k.String()
		if len(s) > MaxString {
			s = s[:MaxString]
		}
		return s
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(k.Int(), 10)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return strconv.FormatUint(k.Uint(), 10)
	case reflect.Bool:
		return strconv.FormatBool(k.Bool())
	case reflect.Float32, reflect.Float64:
		return strconv.FormatFloat(k.Float(), 'g', -1, 64)
	case reflect.Interface:
		if !k.IsNil() {
			return keyText(k.Elem())
		}
		return "nil"
	}
	return k.Type().String()
}

// interpolate fills each {name} in msg with the value of the var of that name: a string
// as it is, other values as JSON. A name with no var stays as written.
func (c *capture) interpolate(msg string, vars []Var) string {
	var b strings.Builder
	for {
		i := strings.IndexByte(msg, '{')
		if i < 0 {
			break
		}
		j := strings.IndexByte(msg[i+1:], '}')
		if j < 0 {
			break
		}
		name := msg[i+1 : i+1+j]
		b.WriteString(msg[:i])
		if v, ok := lookup(vars, name); ok {
			render(&b, c.value(v), true)
		} else {
			b.WriteString(msg[i : i+2+j])
		}
		msg = msg[i+2+j:]
	}
	b.WriteString(msg)
	s := b.String()
	if len(s) > MaxBytes {
		n := MaxBytes
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		s = s[:n] + "…"
	}
	return s
}

func lookup(vars []Var, name string) (Var, bool) {
	for _, v := range vars {
		if v.name == name {
			return v, true
		}
	}
	return Var{}, false
}

// render writes v as text: a string at the top as it is, everything else as JSON.
func render(b *strings.Builder, v *commonpb.AnyValue, top bool) {
	switch x := v.GetValue().(type) {
	case *commonpb.AnyValue_StringValue:
		if top {
			b.WriteString(x.StringValue)
		} else {
			quote(b, x.StringValue)
		}
	case *commonpb.AnyValue_IntValue:
		b.WriteString(strconv.FormatInt(x.IntValue, 10))
	case *commonpb.AnyValue_DoubleValue:
		b.WriteString(strconv.FormatFloat(x.DoubleValue, 'g', -1, 64))
	case *commonpb.AnyValue_BoolValue:
		b.WriteString(strconv.FormatBool(x.BoolValue))
	case *commonpb.AnyValue_BytesValue:
		quote(b, base64.StdEncoding.EncodeToString(x.BytesValue))
	case *commonpb.AnyValue_ArrayValue:
		b.WriteByte('[')
		for i, e := range x.ArrayValue.GetValues() {
			if i > 0 {
				b.WriteByte(',')
			}
			render(b, e, false)
		}
		b.WriteByte(']')
	case *commonpb.AnyValue_KvlistValue:
		b.WriteByte('{')
		for i, e := range x.KvlistValue.GetValues() {
			if i > 0 {
				b.WriteByte(',')
			}
			quote(b, e.GetKey())
			b.WriteByte(':')
			render(b, e.GetValue(), false)
		}
		b.WriteByte('}')
	default:
		b.WriteString("null")
	}
}

// quote writes s as a JSON string.
func quote(b *strings.Builder, s string) {
	const hex = "0123456789abcdef"
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20:
			b.WriteString(`\u00`)
			b.WriteByte(hex[r>>4])
			b.WriteByte(hex[r&0xf])
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
}

func intValue(i int64) *commonpb.AnyValue {
	return &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: i}}
}

// valid is s as valid UTF-8, which an OTLP string must be.
func valid(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	return strings.ToValidUTF8(s, "�")
}

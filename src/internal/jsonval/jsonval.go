// Package jsonval writes numbers as JSON values a reader keeps exactly: an integer is a
// number while a float64 holds it exactly (up to 2^53 either way) and a decimal string
// beyond, and a float that is not finite (NaN, +Inf, -Inf) is a string. source_run_query
// and the MCP form of function_call answer their rows with these values.
package jsonval

import (
	"encoding/base64"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"strconv"
	"time"

	"google.golang.org/protobuf/types/known/structpb"
)

// MaxExact is the largest integer a JSON number holds exactly.
const MaxExact = 1 << 53

// Int is n as a number, or as a string when it is beyond ±2^53.
func Int(n int64) *structpb.Value {
	if n > MaxExact || n < -MaxExact {
		return structpb.NewStringValue(strconv.FormatInt(n, 10))
	}
	return structpb.NewNumberValue(float64(n))
}

// Uint is u as a number, or as a string when it is beyond 2^53.
func Uint(u uint64) *structpb.Value {
	if u > MaxExact {
		return structpb.NewStringValue(strconv.FormatUint(u, 10))
	}
	return structpb.NewNumberValue(float64(u))
}

// Float is f as a number, or as a string ("NaN", "+Inf", "-Inf") when it is not finite.
func Float(f float64) *structpb.Value {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return structpb.NewStringValue(strconv.FormatFloat(f, 'g', -1, 64))
	}
	return structpb.NewNumberValue(f)
}

// Value is a value DuckDB returned as JSON: a time in RFC 3339, bytes in base64, an
// integer beyond 2^53 or a float that is not finite as a string, a list or a struct as
// JSON, and anything else as its text.
func Value(v any) *structpb.Value {
	switch x := v.(type) {
	case nil:
		return structpb.NewNullValue()
	case bool:
		return structpb.NewBoolValue(x)
	case string:
		return structpb.NewStringValue(x)
	case []byte:
		return structpb.NewStringValue(base64.StdEncoding.EncodeToString(x))
	case time.Time:
		return structpb.NewStringValue(x.UTC().Format(time.RFC3339Nano))
	case float32:
		return Float(float64(x))
	case float64:
		return Float(x)
	case *big.Int:
		if x.IsInt64() {
			return Int(x.Int64())
		}
		return structpb.NewStringValue(x.String())
	case []any:
		l := &structpb.ListValue{Values: make([]*structpb.Value, len(x))}
		for i, e := range x {
			l.Values[i] = Value(e)
		}
		return structpb.NewListValue(l)
	case map[string]any:
		st := &structpb.Struct{Fields: make(map[string]*structpb.Value, len(x))}
		for k, e := range x {
			st.Fields[k] = Value(e)
		}
		return structpb.NewStructValue(st)
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return Int(rv.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return Uint(rv.Uint())
	case reflect.Map:
		st := &structpb.Struct{Fields: make(map[string]*structpb.Value, rv.Len())}
		for it := rv.MapRange(); it.Next(); {
			st.Fields[fmt.Sprint(it.Key().Interface())] = Value(it.Value().Interface())
		}
		return structpb.NewStructValue(st)
	}
	return structpb.NewStringValue(fmt.Sprint(v))
}

// List is one row of a query as a list of Values.
func List(row []any) *structpb.ListValue {
	l := &structpb.ListValue{Values: make([]*structpb.Value, len(row))}
	for i, v := range row {
		l.Values[i] = Value(v)
	}
	return l
}

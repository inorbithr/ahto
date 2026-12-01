// Package jsonval writes numbers as JSON values a reader keeps exactly: an integer is a
// number while a float64 holds it exactly (up to 2^53 either way) and a decimal string
// beyond, and a float that is not finite (NaN, +Inf, -Inf) is a string. source_run_query
// and the MCP form of function_call answer their rows with these values.
package jsonval

import (
	"math"
	"strconv"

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

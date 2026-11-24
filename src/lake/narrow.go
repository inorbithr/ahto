package lake

import "math"

// integer is the integer types Int32 and Int16 take.
type integer interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 | ~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64
}

// Int32 fits a count or size into an int32 column or API field, saturating at 0 and at
// math.MaxInt32; Git objects and counts that large are not expected.
func Int32[N integer](n N) int32 {
	switch {
	case n < 0:
		return 0
	case uint64(n) > math.MaxInt32:
		return math.MaxInt32
	}
	return int32(n) //nolint:gosec // in range: checked above
}

// Int16 is Int32 for an int16 column.
func Int16[N integer](n N) int16 {
	switch {
	case n < 0:
		return 0
	case uint64(n) > math.MaxInt16:
		return math.MaxInt16
	}
	return int16(n) //nolint:gosec // in range: checked above
}

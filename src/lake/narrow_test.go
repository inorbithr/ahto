package lake

import (
	"math"
	"testing"
)

func TestNarrow(t *testing.T) {
	if Int32(-5) != 0 || Int32(int64(7)) != 7 || Int32(int64(math.MaxInt64)) != math.MaxInt32 || Int32(uint64(math.MaxUint64)) != math.MaxInt32 {
		t.Fatal("Int32 does not saturate")
	}
	if Int16(-1) != 0 || Int16(3) != 3 || Int16(70000) != math.MaxInt16 {
		t.Fatal("Int16 does not saturate")
	}
}

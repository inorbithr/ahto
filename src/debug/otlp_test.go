package debug

import (
	"math"
	"testing"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
)

// A value a probe captured keeps its JSON type at every depth: a struct's int field is a
// number, not a quoted string, and only what JSON cannot hold (NaN, infinity) is text.
func TestJSONValueKeepsTypes(t *testing.T) {
	i := func(n int64) *commonpb.AnyValue {
		return &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: n}}
	}
	f := func(n float64) *commonpb.AnyValue {
		return &commonpb.AnyValue{Value: &commonpb.AnyValue_DoubleValue{DoubleValue: n}}
	}
	b := &commonpb.AnyValue{Value: &commonpb.AnyValue_BoolValue{BoolValue: true}}
	item := &commonpb.AnyValue{Value: &commonpb.AnyValue_KvlistValue{KvlistValue: &commonpb.KeyValueList{Values: []*commonpb.KeyValue{
		{Key: "Cents", Value: i(1200)},
		{Key: "Rate", Value: f(0.5)},
		{Key: "Gift", Value: b},
		{Key: "Big", Value: i(math.MaxInt64)},
		{Key: "Odd", Value: f(math.NaN())},
		{Key: "Far", Value: f(math.Inf(1))},
		{Key: "SKU", Value: str("a-1")},
	}}}}
	list := &commonpb.AnyValue{Value: &commonpb.AnyValue_ArrayValue{ArrayValue: &commonpb.ArrayValue{Values: []*commonpb.AnyValue{item, i(-3)}}}}

	got := string(jsonValue(list))
	want := `[{"Big":9223372036854775807,"Cents":1200,"Far":"+Inf","Gift":true,"Odd":"NaN","Rate":0.5,"SKU":"a-1"},-3]`
	if got != want {
		t.Fatalf("jsonValue:\n got %s\nwant %s", got, want)
	}
}

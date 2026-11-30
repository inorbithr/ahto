package protocol

import (
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"
)

// Stamp is t as a Timestamp, and nil for the zero time, so an unset time stays unset
// on the wire.
func Stamp(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

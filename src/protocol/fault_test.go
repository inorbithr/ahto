package protocol

import (
	"errors"
	"testing"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// A detail the edit function refuses is left out of the error and the message is replaced; an
// error that loses nothing, and every error of an unfiltered call, is returned as it is.
func TestFaultEditsErrorDetails(t *testing.T) {
	st, err := status.New(codes.Aborted, "task x changed").WithDetails(&taskv1.Conflict{Current: &taskv1.Task{Id: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	in := st.Err()
	for name, s := range map[string]*Stream{
		"unfiltered": {},
		"keeps":      {redact: func(proto.Message) error { return nil }},
	} {
		if got := s.fault(in); !errors.Is(got, in) {
			t.Errorf("%s: %v", name, got)
		}
	}
	s := &Stream{redact: func(proto.Message) error { return errors.New("no") }}
	got := status.Convert(s.fault(in))
	if got.Code() != codes.Aborted || got.Message() != errorCut || len(got.Details()) != 0 {
		t.Errorf("refused detail: %v %q %v", got.Code(), got.Message(), got.Details())
	}
}

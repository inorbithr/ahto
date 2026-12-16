package protocol

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// Problem is the error body of every surface.
type Problem struct {
	// Status is the HTTP status that goes with the code.
	Status int `json:"-"`
	// Code is the gRPC code in snake case, for example "not_found".
	Code string `json:"code"`
	// Message is the backend's message.
	Message string `json:"message"`
	// Details are the backend's error details, each as protobuf JSON with the field names of the .proto file.
	Details []json.RawMessage `json:"details,omitempty"`
	// RetryAfter is how long the backend asks the caller to wait (a google.rpc.RetryInfo
	// detail), 0 when it asks nothing. Only an answer that says the work goes on carries it.
	RetryAfter time.Duration `json:"-"`
}

// invalid marks an error as the caller's: bad JSON, an unknown field, a bad path value.
func invalid(err error) error {
	return status.Error(codes.InvalidArgument, err.Error())
}

// FromError turns an error from a backend or from the gateway into a Problem.
func FromError(err error) Problem {
	st, ok := status.FromError(err)
	if !ok && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		st = status.FromContextError(err)
	}
	p := Problem{Status: httpStatus(st.Code()), Code: transcode.Snake(st.Code().String()), Message: st.Message()}
	for _, d := range st.Proto().GetDetails() {
		var ri errdetails.RetryInfo
		if d.MessageIs(&ri) && d.UnmarshalTo(&ri) == nil {
			p.RetryAfter = ri.GetRetryDelay().AsDuration()
		}
		raw, err := transcode.MarshalOptions(true).Marshal(d)
		if err != nil {
			// The detail's type is not compiled in: say which type it was.
			raw, _ = json.Marshal(map[string]string{"@type": d.GetTypeUrl()})
		}
		p.Details = append(p.Details, raw)
	}
	return p
}

// JSON returns the problem as JSON.
func (p Problem) JSON() []byte {
	raw, _ := json.Marshal(p)
	return raw
}

// httpStatus is the mapping of google.rpc.Code to HTTP.
func httpStatus(c codes.Code) int {
	switch c {
	case codes.OK:
		return http.StatusOK
	case codes.Canceled:
		return 499
	case codes.InvalidArgument, codes.FailedPrecondition, codes.OutOfRange:
		return http.StatusBadRequest
	case codes.DeadlineExceeded:
		return http.StatusGatewayTimeout
	case codes.NotFound:
		return http.StatusNotFound
	case codes.AlreadyExists, codes.Aborted:
		return http.StatusConflict
	case codes.PermissionDenied:
		return http.StatusForbidden
	case codes.Unauthenticated:
		return http.StatusUnauthorized
	case codes.ResourceExhausted:
		return http.StatusTooManyRequests
	case codes.Unimplemented:
		return http.StatusNotImplemented
	case codes.Unavailable:
		return http.StatusServiceUnavailable
	}
	return http.StatusInternalServerError
}

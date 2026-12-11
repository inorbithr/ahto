package protocol

import (
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ErrorDomain is the domain of every google.rpc.ErrorInfo the gateway sends.
const ErrorDomain = "ahto"

// The reasons of the three refusals that arrive as permission_denied. A caller tells them
// apart by details[0].reason (an ErrorInfo), never by the message.
const (
	// ReasonFolderOnRemote: a folder add while the gateway accepts remote clients.
	ReasonFolderOnRemote = "folder_on_remote"
	// ReasonRemoteWrite: a write without the write token on a gateway that accepts remote
	// callers (protocol.allow_remote) with sign-in off, whatever its listen address (ADR 0071).
	ReasonRemoteWrite = "remote_write"
	// ReasonTooManyStreams: the person holds the most open streams (protocol.limits.streams).
	ReasonTooManyStreams = "too_many_streams"
	// ReasonWriteToken: a write that lacks the write token of a loopback gateway with
	// identity off.
	ReasonWriteToken = "write_token_required" //nolint:gosec // a reason code, not a credential
)

// ReasonStatus is a status of code with an ErrorInfo detail: the reason and the metadata a
// program tests instead of the message. The message is unchanged.
func ReasonStatus(code codes.Code, reason, msg string, md map[string]string) error {
	st := status.New(code, msg)
	if d, err := st.WithDetails(&errdetails.ErrorInfo{Reason: reason, Domain: ErrorDomain, Metadata: md}); err == nil {
		st = d
	}
	return st.Err()
}

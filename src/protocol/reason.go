package protocol

import (
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ErrorDomain is the domain of every google.rpc.ErrorInfo the gateway sends.
const ErrorDomain = "ahto"

// The reasons of the refusals that arrive as permission_denied. A caller tells them
// apart by details[0].reason (an ErrorInfo), never by the message.
const (
	// ReasonFolderOnRemote: a folder add while the gateway accepts remote clients.
	ReasonFolderOnRemote = "folder_on_remote"
	// ReasonRemoteWrite: a write without the write token on a gateway that accepts remote
	// callers (protocol.allow_remote) with sign-in off, whatever its listen address (ADR 0071).
	ReasonRemoteWrite = "remote_write"
	// ReasonPhoneLinkDisabled: a PhoneLinkService call on a gateway with p2p.phone.enabled off
	// (not_found; RFC 0052).
	ReasonPhoneLinkDisabled = "phone_link_disabled"
	// ReasonNetworkingOff: the same call where the phone link is on and p2p.enabled is off
	// (not_found): the link runs again when networking does.
	ReasonNetworkingOff = "networking_off"
	// ReasonIdentityOff: a call to an identity rpc on a gateway that has no identity service, and
	// no network founded on this node waits for a restart. ReasonRestartRequired: the same call
	// when a network was founded or joined since the gateway started, so the identity service
	// mounts at its next start.
	ReasonIdentityOff = "identity_off"
	// ReasonIdentitySwitched: sign-in was turned on since this stream began.
	ReasonIdentitySwitched = "identity_switched"
	ReasonRestartRequired  = "restart_required"
	// ReasonForeignOrigin: a write that carries the session cookie from a page that is not the
	// gateway's own origin.
	ReasonForeignOrigin = "foreign_origin"
	// ReasonTooManyStreams: the person holds the most open streams (protocol.limits.streams).
	ReasonTooManyStreams = "too_many_streams"
	// ReasonWriteToken: a write that lacks the write token of a loopback gateway with
	// identity off.
	ReasonWriteToken = "write_token_required" //nolint:gosec // a reason code, not a credential
	// ReasonWriteTokenInvalid: a write that sent a write token which is not the gateway's.
	// No token sent stays ReasonWriteToken (or ReasonRemoteWrite on a gateway with allow_remote).
	ReasonWriteTokenInvalid = "write_token_invalid" //nolint:gosec // a reason code, not a credential
	// ReasonNotThisMachine: a call to a service kept for callers on this machine.
	ReasonNotThisMachine = "not_this_machine"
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

// Prefix is err, a status, with prefix before its message: its code, reason and metadata stay.
func Prefix(prefix string, err error) error {
	p := status.Convert(err).Proto()
	p.Message = prefix + p.GetMessage()
	return status.FromProto(p).Err()
}

// Meta is the value of key in the ErrorInfo metadata of err, "" when there is none.
func Meta(err error, key string) string {
	for _, d := range status.Convert(err).Details() {
		if ei, ok := d.(*errdetails.ErrorInfo); ok {
			return ei.GetMetadata()[key]
		}
	}
	return ""
}

// Reason is the ErrorInfo reason of err, or "" when err is not a status that carries one:
// what a program reads from a failed call instead of its message.
func Reason(err error) string {
	for _, d := range status.Convert(err).Details() {
		if ei, ok := d.(*errdetails.ErrorInfo); ok {
			return ei.GetReason()
		}
	}
	return ""
}

// Package keyrule is the one rule for which gateway calls take an Idempotency-Key, and the
// header names a client and the gateway share (atlas/rfc/0049, A6). It imports only the
// descriptors and the transcoder's rpc table, never the gateway, so the CLI and the Go SDK
// can use it without linking the gateway (TestDepsStayLight). protocol.KeyedMethod,
// protocol.ReadOnly and protocol.Secret are thin names for it.
package keyrule

import (
	"net/http"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"

	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// Headers of idempotent requests (atlas/rfc/0032).
const (
	// HeaderIdempotencyKey names one write a client may send again: the gateway runs it
	// once and answers a repeat with the first answer.
	HeaderIdempotencyKey = "Idempotency-Key"
	// HeaderIdempotencyReplayed is "true" on an answer given again for a repeated key.
	HeaderIdempotencyReplayed = "Idempotency-Replayed"
	// MaxIdempotencyKey is the longest key, in bytes.
	MaxIdempotencyKey = 255
	// WriteHeader carries the gateway's write token on a gRPC call.
	WriteHeader = "ahto-write"
	// SessionService is the one service whose answers may set a caller's session.
	SessionService = "ahto.identity.v1.IdentityService"
)

// ValidKey reports whether k is an Idempotency-Key a gateway takes: 1 to 255 printable
// ASCII characters.
func ValidKey(k string) bool {
	if k == "" || len(k) > MaxIdempotencyKey {
		return false
	}
	for i := range len(k) {
		if k[i] < 0x20 || k[i] > 0x7e {
			return false
		}
	}
	return true
}

// MethodOptions is the rpc's options with the extension ext readable. Options parsed
// before the extension was registered keep it as unknown bytes; those are read again.
func MethodOptions(rpc *transcode.Rpc, ext protoreflect.ExtensionType) *descriptorpb.MethodOptions {
	opts, _ := rpc.Method.Options().(*descriptorpb.MethodOptions)
	if opts == nil {
		return nil
	}
	if !proto.HasExtension(opts, ext) && len(opts.ProtoReflect().GetUnknown()) > 0 {
		b, err := proto.Marshal(opts)
		again := &descriptorpb.MethodOptions{}
		if err != nil || (proto.UnmarshalOptions{Resolver: protoregistry.GlobalTypes}).Unmarshal(b, again) != nil {
			return nil
		}
		opts = again
	}
	return opts
}

// Hints is the rpc's (ahto.base.v1.tool) option, nil when it has none.
func Hints(rpc *transcode.Rpc) *basev1.ToolHints {
	opts := MethodOptions(rpc, basev1.E_Tool)
	if opts == nil {
		return nil
	}
	h, _ := proto.GetExtension(opts, basev1.E_Tool).(*basev1.ToolHints)
	return h
}

// Level is the rpc's proto idempotency_level option.
func Level(rpc *transcode.Rpc) descriptorpb.MethodOptions_IdempotencyLevel {
	opts, _ := rpc.Method.Options().(*descriptorpb.MethodOptions)
	return opts.GetIdempotencyLevel()
}

// ReadOnly says whether an rpc changes nothing: the tool read_only hint when set, else a
// GET binding, or the proto option idempotency_level = NO_SIDE_EFFECTS on a read sent as
// POST (RunQuery, a stream).
func ReadOnly(rpc *transcode.Rpc) bool {
	if h := Hints(rpc); h != nil && h.ReadOnly != nil {
		return h.GetReadOnly()
	}
	if len(rpc.Bindings) > 0 && rpc.Bindings[0].Verb == http.MethodGet {
		return true
	}
	return Level(rpc) == descriptorpb.MethodOptions_NO_SIDE_EFFECTS
}

// Secret says whether an rpc carries a secret in its request or answer: its
// (ahto.base.v1.tool) secret, or any identity_ tool. No replay store keeps its answer
// and the call log keeps none of its arguments or result.
func Secret(rpc *transcode.Rpc) bool {
	if h := Hints(rpc); h != nil && h.GetSecret() {
		return true
	}
	return strings.HasPrefix(rpc.Tool, "identity_")
}

// Rpc says whether an Idempotency-Key applies to a call: a unary write that is not a
// sign-in or sign-out, nor one that carries a secret.
func Rpc(rpc *transcode.Rpc) bool {
	return !rpc.Streaming() && !ReadOnly(rpc) && rpc.Method.Parent().FullName() != SessionService &&
		!Secret(rpc)
}

// Method says whether a call to the gRPC method (the "/package.Service/Method" path) may
// carry an Idempotency-Key: Rpc applied to the method's descriptor in this binary. A method
// this binary does not know is not keyed.
func Method(fullMethod string) bool {
	name := protoreflect.FullName(strings.ReplaceAll(strings.TrimPrefix(fullMethod, "/"), "/", "."))
	d, err := protoregistry.GlobalFiles.FindDescriptorByName(name)
	if err != nil {
		return false
	}
	md, ok := d.(protoreflect.MethodDescriptor)
	if !ok {
		return false
	}
	// The backend is the second part of the package, "identity" in ahto.identity.v1: Secret
	// reads it in the tool name (openapi.go names backends the same way).
	parts := strings.Split(string(md.ParentFile().Package()), ".")
	if len(parts) < 2 {
		return false
	}
	rpcs, err := transcode.Rpcs(parts[1], []protoreflect.ServiceDescriptor{md.Parent().(protoreflect.ServiceDescriptor)})
	if err != nil {
		return false
	}
	for i := range rpcs {
		if rpcs[i].Method == md {
			return Rpc(&rpcs[i])
		}
	}
	return false
}

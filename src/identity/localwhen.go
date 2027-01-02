package identity

import (
	"context"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/protocol"
)

// LocalWhen is Local for a gateway that starts without sign-in: get is the service once there is one.
// The gateway mounts it at its start, as an in-process server takes no service later, and serves it only
// while sign-in is on (protocol.Local.WithSignIn). A call that comes too early is refused.
func LocalWhen(get func() *Service) protocol.Local {
	desc := identityv1.IdentityService_ServiceDesc
	now := func() (any, error) {
		if s := get(); s != nil {
			return s, nil
		}
		return nil, protocol.ReasonStatus(codes.FailedPrecondition, protocol.ReasonIdentityOff, "sign-in is off on this gateway", nil)
	}
	desc.Methods = make([]grpc.MethodDesc, len(desc.Methods))
	for i, m := range identityv1.IdentityService_ServiceDesc.Methods {
		desc.Methods[i] = grpc.MethodDesc{MethodName: m.MethodName, Handler: func(_ any, ctx context.Context, dec func(any) error, ic grpc.UnaryServerInterceptor) (any, error) {
			s, err := now()
			if err != nil {
				return nil, err
			}
			return m.Handler(s, ctx, dec, ic)
		}}
	}
	desc.Streams = make([]grpc.StreamDesc, len(desc.Streams))
	for i, st := range identityv1.IdentityService_ServiceDesc.Streams {
		desc.Streams[i] = st
		desc.Streams[i].Handler = func(_ any, ss grpc.ServerStream) error {
			s, err := now()
			if err != nil {
				return err
			}
			return st.Handler(s, ss)
		}
	}
	return protocol.Local{Name: "identity", Desc: &desc, Impl: identityv1.UnimplementedIdentityServiceServer{}, WithSignIn: true}
}

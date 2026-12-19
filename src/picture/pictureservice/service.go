// Package pictureservice serves the picture package over the gateway (PictureService): the
// one way a terminal app on this machine makes and checks the pictures an ask carries to the
// phone, so it keeps no copy of the format (RFC 0060, ADR 0081).
package pictureservice

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/inorbithr/ahto/sdk/go"
	picturev1 "github.com/inorbithr/ahto/sdk/go/ahto/picture/v1"
	"github.com/inorbithr/ahto/src/internal/redact"
	"github.com/inorbithr/ahto/src/picture"
	"github.com/inorbithr/ahto/src/protocol"
)

// Name is the service's name on the gateway.
const Name = "picture"

// DefaultMaxBytes is the picture size Make allows when the request names none: the detail
// budget (the phone hub checks the whole detail against it again when it forwards it).
const DefaultMaxBytes = 64 << 10

// mask is the gateway's masker: control characters out, secrets masked (internal/redact).
func mask(word string) string { return redact.Text(word, picture.MaxText) }

// Server implements picturev1.PictureServiceServer.
type Server struct {
	picturev1.UnimplementedPictureServiceServer
}

// New is the service.
func New() *Server { return &Server{} }

// Local is the service as the gateway serves it in this process.
func (s *Server) Local() (protocol.Local, error) {
	files, err := pb.Files()
	if err != nil {
		return protocol.Local{}, err
	}
	return protocol.Local{Name: Name, Desc: &picturev1.PictureService_ServiceDesc, Impl: s, Files: files}, nil
}

func refusal(err error) *picturev1.Refusal {
	if r := picture.AsRefusal(err); r != nil {
		return &picturev1.Refusal{Code: string(r.Code), Path: r.Field, Message: r.Msg}
	}
	return &picturev1.Refusal{Code: string(picture.CodeBadInput), Message: err.Error()}
}

// Make makes one picture, or says why not.
func (s *Server) Make(_ context.Context, req *picturev1.MakeRequest) (*picturev1.MakeResponse, error) {
	if len(req.GetSource()) > picture.MaxBytes {
		return nil, status.Errorf(codes.InvalidArgument, "source is at most %d bytes", picture.MaxBytes)
	}
	limit := int(req.GetMaxBytes())
	switch {
	case limit == 0:
		limit = DefaultMaxBytes
	case limit < 0 || limit > picture.MaxBytes:
		return nil, status.Errorf(codes.InvalidArgument, "max_bytes is 1 to %d", picture.MaxBytes)
	}
	m, err := picture.Make(req.GetSource(), req.GetFor(), mask)
	if err != nil {
		return &picturev1.MakeResponse{Refusals: []*picturev1.Refusal{refusal(err)}}, nil
	}
	if len(m.JSON) > limit {
		return &picturev1.MakeResponse{Refusals: []*picturev1.Refusal{{
			Code:    string(picture.CodeTooBig),
			Message: "the picture is " + itoa(len(m.JSON)) + " bytes, more than the " + itoa(limit) + " allowed",
		}}}, nil
	}
	by := picturev1.MadeBy_MADE_BY_VIEW
	switch m.From {
	case picture.MadeMermaid:
		by = picturev1.MadeBy_MADE_BY_MERMAID
	case picture.MadeText:
		by = picturev1.MadeBy_MADE_BY_TEXT
	}
	return &picturev1.MakeResponse{Picture: m.JSON, Text: m.Picture.Text, MadeBy: by, Reason: m.Why}, nil
}

// Check checks one picture and masks nothing.
func (s *Server) Check(_ context.Context, req *picturev1.CheckRequest) (*picturev1.CheckResponse, error) {
	if len(req.GetPicture()) > picture.MaxBytes {
		return nil, status.Errorf(codes.InvalidArgument, "picture is at most %d bytes", picture.MaxBytes)
	}
	if err := picture.Check(req.GetPicture()); err != nil {
		return &picturev1.CheckResponse{Refusals: []*picturev1.Refusal{refusal(err)}}, nil
	}
	return &picturev1.CheckResponse{Ok: true}, nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var d [20]byte
	i := len(d)
	for ; n > 0; n /= 10 {
		i--
		d[i] = byte('0' + n%10)
	}
	return string(d[i:])
}

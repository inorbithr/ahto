package history

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	pb "github.com/inorbithr/ahto/sdk/go"
	historyv1 "github.com/inorbithr/ahto/sdk/go/ahto/history/v1"
	"github.com/inorbithr/ahto/src/internal/paging"
	"github.com/inorbithr/ahto/src/protocol"
)

// Name is the service's name in the gateway.
const Name = "history"

// The reasons of refusals.
const (
	ReasonOff  = "history_off"
	ReasonFull = "store_full"
)

// LocalOwner owns the rows when sign-in is off: the gateway then serves only a caller on
// this machine that holds its write token.
const LocalOwner = "local"

// Server is HistoryService. A nil store is history switched off.
type Server struct {
	historyv1.UnimplementedHistoryServiceServer
	st  *Store
	set Settings
}

// NewServer serves st, or with a nil st says that history is off.
func NewServer(st *Store, s Settings) *Server { return &Server{st: st, set: s} }

// Local mounts the service for callers on this machine only.
func (s *Server) Local() (protocol.Local, error) {
	files, err := pb.Files()
	if err != nil {
		return protocol.Local{}, err
	}
	return protocol.Local{Name: Name, Desc: &historyv1.HistoryService_ServiceDesc, Impl: s, Files: files, ThisMachineOnly: true}, nil
}

// owner is the signed-in person the gateway named, or LocalOwner with sign-in off. No
// request field names an owner.
func (s *Server) owner(ctx context.Context) (string, error) {
	if s.st == nil {
		return "", protocol.ReasonStatus(codes.FailedPrecondition, ReasonOff, "history is off (history.enabled)", nil)
	}
	if p := protocol.FromGateway(ctx, protocol.MDPerson); p != "" {
		return "p:" + p, nil
	}
	return LocalOwner, nil
}

func fail(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrNotFound):
		return status.Error(codes.NotFound, "not found")
	case errors.Is(err, ErrFull):
		return protocol.ReasonStatus(codes.ResourceExhausted, ReasonFull, "the disk is full", nil)
	}
	return err
}

// GetHistoryStatus implements HistoryService.
func (s *Server) GetHistoryStatus(ctx context.Context, _ *historyv1.GetHistoryStatusRequest) (*historyv1.GetHistoryStatusResponse, error) {
	out := &historyv1.GetHistoryStatusResponse{KeepDays: uint32(s.set.KeepDays), MaxBytes: uint64(s.set.MaxBytes)} //nolint:gosec // both are 0 or more
	if s.st != nil {
		owner, err := s.owner(ctx)
		if err != nil {
			return nil, err
		}
		if out, err = s.st.Status(ctx, owner); err != nil {
			return nil, fail(err)
		}
	}
	out.MaxBatchBytes, out.MaxBatchEvents, out.MaxBatchParts = MaxBatchBytes, MaxBatchEvents, MaxBatchParts
	out.MaxPartBytes, out.MaxHasDigests = MaxPartBytes, MaxHasDigests
	return out, nil
}

func digests(ds [][]byte) error {
	for _, d := range ds {
		if len(d) != sha256.Size {
			return status.Errorf(codes.InvalidArgument, "a digest is %d bytes, not %d", len(d), sha256.Size)
		}
	}
	return nil
}

// HasHistoryParts implements HistoryService.
func (s *Server) HasHistoryParts(ctx context.Context, req *historyv1.HasHistoryPartsRequest) (*historyv1.HasHistoryPartsResponse, error) {
	owner, err := s.owner(ctx)
	if err != nil {
		return nil, err
	}
	if len(req.GetDigests()) > MaxHasDigests {
		return nil, status.Errorf(codes.InvalidArgument, "digests has %d entries, the most is %d", len(req.GetDigests()), MaxHasDigests)
	}
	if err := digests(req.GetDigests()); err != nil {
		return nil, err
	}
	missing, err := s.st.Missing(ctx, owner, req.GetDigests())
	if err != nil {
		return nil, fail(err)
	}
	return &historyv1.HasHistoryPartsResponse{Missing: missing}, nil
}

// PutHistoryBatch implements HistoryService.
func (s *Server) PutHistoryBatch(ctx context.Context, req *historyv1.PutHistoryBatchRequest) (*historyv1.PutHistoryBatchResponse, error) {
	owner, err := s.owner(ctx)
	if err != nil {
		return nil, err
	}
	if n := len(req.GetEvents()); n > MaxBatchEvents {
		return nil, status.Errorf(codes.InvalidArgument, "events has %d entries, the most is %d", n, MaxBatchEvents)
	}
	if n := max(len(req.GetParts()), len(req.GetSessions())); n > MaxBatchParts {
		return nil, status.Errorf(codes.InvalidArgument, "parts or sessions has %d entries, the most is %d", n, MaxBatchParts)
	}
	if n := proto.Size(req); n > MaxBatchBytes {
		return nil, status.Errorf(codes.InvalidArgument, "the request is %d bytes, the most is %d", n, MaxBatchBytes)
	}
	for _, p := range req.GetParts() {
		if err := digests([][]byte{p.GetDigest()}); err != nil {
			return nil, err
		}
	}
	res, err := s.st.PutBatch(ctx, owner, req)
	return res, fail(err)
}

// ListHistorySessions implements HistoryService.
func (s *Server) ListHistorySessions(ctx context.Context, req *historyv1.ListHistorySessionsRequest) (*historyv1.ListHistorySessionsResponse, error) {
	owner, err := s.owner(ctx)
	if err != nil {
		return nil, err
	}
	n, offset, err := paging.Args(req, 50, 200)
	if err != nil {
		return nil, err
	}
	sessions, total, err := s.st.Sessions(ctx, owner, req.GetProgram(), n, offset)
	if err != nil {
		return nil, fail(err)
	}
	return &historyv1.ListHistorySessionsResponse{Sessions: sessions, TotalSize: uint64(total), NextPageToken: paging.Next(req, offset, len(sessions), total)}, nil //nolint:gosec // a count
}

// ListHistoryEvents implements HistoryService.
func (s *Server) ListHistoryEvents(ctx context.Context, req *historyv1.ListHistoryEventsRequest) (*historyv1.ListHistoryEventsResponse, error) {
	owner, err := s.owner(ctx)
	if err != nil {
		return nil, err
	}
	n, offset, err := paging.Args(req, 100, 500)
	if err != nil {
		return nil, err
	}
	if len(req.GetKinds()) > 64 {
		return nil, status.Error(codes.InvalidArgument, "kinds has over 64 entries")
	}
	events, more, err := s.st.Events(ctx, owner, req.GetSessionId(), req.GetKinds(), req.GetNewestFirst(), n, offset)
	if err != nil {
		return nil, fail(err)
	}
	total := offset + len(events)
	if more {
		total++
	}
	return &historyv1.ListHistoryEventsResponse{Events: events, NextPageToken: paging.Next(req, offset, len(events), total)}, nil
}

// GetHistoryPart implements HistoryService.
func (s *Server) GetHistoryPart(ctx context.Context, req *historyv1.GetHistoryPartRequest) (*historyv1.GetHistoryPartResponse, error) {
	owner, err := s.owner(ctx)
	if err != nil {
		return nil, err
	}
	d, err := hex.DecodeString(req.GetDigestHex())
	if err != nil || len(d) != sha256.Size {
		return nil, status.Error(codes.InvalidArgument, "digest_hex is not 64 hex digits")
	}
	res, err := s.st.Part(ctx, owner, d, req.GetEncoding())
	return res, fail(err)
}

// GetHistoryParts implements HistoryService.
func (s *Server) GetHistoryParts(ctx context.Context, req *historyv1.GetHistoryPartsRequest) (*historyv1.GetHistoryPartsResponse, error) {
	owner, err := s.owner(ctx)
	if err != nil {
		return nil, err
	}
	if len(req.GetDigests()) > MaxHasDigests {
		return nil, status.Errorf(codes.InvalidArgument, "digests has %d entries, the most is %d", len(req.GetDigests()), MaxHasDigests)
	}
	if err := digests(req.GetDigests()); err != nil {
		return nil, err
	}
	res, err := s.st.Parts(ctx, owner, req.GetDigests(), req.GetEncoding())
	return res, fail(err)
}

// ForgetHistory implements HistoryService.
func (s *Server) ForgetHistory(ctx context.Context, req *historyv1.ForgetHistoryRequest) (*historyv1.ForgetHistoryResponse, error) {
	owner, err := s.owner(ctx)
	if err != nil {
		return nil, err
	}
	session := req.GetSessionId()
	switch {
	case req.GetEverything():
		if req.GetConfirm() != "forget-all" {
			return nil, status.Error(codes.InvalidArgument, `everything needs confirm "forget-all"`)
		}
		session = ""
	case session == "":
		return nil, status.Error(codes.InvalidArgument, "name session_id or everything")
	}
	f, err := s.st.Forget(ctx, owner, session)
	if err != nil {
		return nil, fail(err)
	}
	return &historyv1.ForgetHistoryResponse{RemovedEvents: uint64(f.Events), RemovedParts: uint64(f.Parts), RemovedBytes: uint64(f.Bytes), Rewritten: f.Rewritten}, nil //nolint:gosec // counts
}

package light

import (
	"context"
	"errors"
	"io"
	"slices"

	"github.com/apache/arrow-go/v18/arrow/flight"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
)

// Typed calls (#830): a source_* tool that runs engine code (blame, the schema of the
// lake, the repositories) is one Flight DoAction on the query service, not a chatty run
// of SELECTs. The action type is ActionPrefix plus the rpc's name, the body is the
// request message as the proto wire form, and the one result is the response message.
// The service answers them with the engine of the full build (source.Server), so the
// answers are the full build's. Typed (rpcs.go) lists the rpcs; the service refuses any other.
const ActionPrefix = "ahto.source.v1."

// Caller is a Selector that can also run a typed call on the service. Client is one.
type Caller interface {
	Call(ctx context.Context, rpc string, req, resp proto.Message) error
}

var _ Caller = (*Client)(nil)

// Call runs the typed call rpc (a name in Typed) on the service: req out, resp in.
func (c *Client) Call(ctx context.Context, rpc string, req, resp proto.Message) error {
	body, err := proto.Marshal(req)
	if err != nil {
		return err
	}
	stream, err := c.fc.Client.DoAction(c.auth(ctx), &flight.Action{Type: ActionPrefix + rpc, Body: body})
	if err != nil {
		return err
	}
	res, err := stream.Recv()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return errors.New("query service: the typed call answered nothing")
		}
		return err
	}
	// The stream ends after the one result; reading on lets the service's status arrive.
	for {
		if _, err := stream.Recv(); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return err
		}
	}
	return proto.Unmarshal(res.Body, resp)
}

// rpcNames are the rpcs a gateway over sel allows: the SQL ones, and the typed ones when
// sel can call the service.
func rpcNames(sel Selector) []string {
	out := slices.Clone(Rpcs)
	if _, ok := sel.(Caller); ok {
		for _, n := range Typed {
			out = append(out, Name+"."+n)
		}
	}
	return out
}

func errUnimplemented(rpc string) error {
	return status.Error(codes.Unimplemented, "source."+rpc+" needs the query service's typed calls")
}

// call runs rpc through the service's Caller. A Selector that is not a Caller (the
// in-process one) answers Unimplemented.
func call[Resp any, PResp interface {
	*Resp
	proto.Message
}](ctx context.Context, s *Service, rpc string, req proto.Message) (*Resp, error) {
	c, ok := s.sel.(Caller)
	if !ok {
		return nil, errUnimplemented(rpc)
	}
	out := PResp(new(Resp))
	if err := c.Call(ctx, rpc, req, out); err != nil {
		return nil, fail(ctx, err)
	}
	return (*Resp)(out), nil
}

// The typed calls (typedAllowed in rpcs.go): the service runs the full build's code and
// each method only carries the message.
func (s *Service) GetBlame(ctx context.Context, req *sourcev1.GetBlameRequest) (*sourcev1.GetBlameResponse, error) {
	return call[sourcev1.GetBlameResponse](ctx, s, "GetBlame", req)
}

func (s *Service) GetSchema(ctx context.Context, req *sourcev1.GetSchemaRequest) (*sourcev1.GetSchemaResponse, error) {
	return call[sourcev1.GetSchemaResponse](ctx, s, "GetSchema", req)
}

func (s *Service) ListRepositories(ctx context.Context, req *sourcev1.ListRepositoriesRequest) (*sourcev1.ListRepositoriesResponse, error) {
	return call[sourcev1.ListRepositoriesResponse](ctx, s, "ListRepositories", req)
}

func (s *Service) ListRefs(ctx context.Context, req *sourcev1.ListRefsRequest) (*sourcev1.ListRefsResponse, error) {
	return call[sourcev1.ListRefsResponse](ctx, s, "ListRefs", req)
}

func (s *Service) Resolve(ctx context.Context, req *sourcev1.ResolveRequest) (*sourcev1.ResolveResponse, error) {
	return call[sourcev1.ResolveResponse](ctx, s, "Resolve", req)
}

func (s *Service) GetTree(ctx context.Context, req *sourcev1.GetTreeRequest) (*sourcev1.GetTreeResponse, error) {
	return call[sourcev1.GetTreeResponse](ctx, s, "GetTree", req)
}

func (s *Service) GetFile(ctx context.Context, req *sourcev1.GetFileRequest) (*sourcev1.GetFileResponse, error) {
	return call[sourcev1.GetFileResponse](ctx, s, "GetFile", req)
}

func (s *Service) GetSyntax(ctx context.Context, req *sourcev1.GetSyntaxRequest) (*sourcev1.GetSyntaxResponse, error) {
	return call[sourcev1.GetSyntaxResponse](ctx, s, "GetSyntax", req)
}

func (s *Service) ListHistory(ctx context.Context, req *sourcev1.ListHistoryRequest) (*sourcev1.ListHistoryResponse, error) {
	return call[sourcev1.ListHistoryResponse](ctx, s, "ListHistory", req)
}

func (s *Service) GetCommit(ctx context.Context, req *sourcev1.GetCommitRequest) (*sourcev1.GetCommitResponse, error) {
	return call[sourcev1.GetCommitResponse](ctx, s, "GetCommit", req)
}

func (s *Service) GetReview(ctx context.Context, req *sourcev1.GetReviewRequest) (*sourcev1.GetReviewResponse, error) {
	return call[sourcev1.GetReviewResponse](ctx, s, "GetReview", req)
}

func (s *Service) FindFiles(ctx context.Context, req *sourcev1.FindFilesRequest) (*sourcev1.FindFilesResponse, error) {
	return call[sourcev1.FindFilesResponse](ctx, s, "FindFiles", req)
}

func (s *Service) GetActivity(ctx context.Context, req *sourcev1.GetActivityRequest) (*sourcev1.GetActivityResponse, error) {
	return call[sourcev1.GetActivityResponse](ctx, s, "GetActivity", req)
}

func (s *Service) ListFileStats(ctx context.Context, req *sourcev1.ListFileStatsRequest) (*sourcev1.ListFileStatsResponse, error) {
	return call[sourcev1.ListFileStatsResponse](ctx, s, "ListFileStats", req)
}

func (s *Service) GetFileSummary(ctx context.Context, req *sourcev1.GetFileSummaryRequest) (*sourcev1.GetFileSummaryResponse, error) {
	return call[sourcev1.GetFileSummaryResponse](ctx, s, "GetFileSummary", req)
}

func (s *Service) ListAuthors(ctx context.Context, req *sourcev1.ListAuthorsRequest) (*sourcev1.ListAuthorsResponse, error) {
	return call[sourcev1.ListAuthorsResponse](ctx, s, "ListAuthors", req)
}

func (s *Service) GetUpkeep(ctx context.Context, req *sourcev1.GetUpkeepRequest) (*sourcev1.GetUpkeepResponse, error) {
	return call[sourcev1.GetUpkeepResponse](ctx, s, "GetUpkeep", req)
}

func (s *Service) Search(ctx context.Context, req *sourcev1.SearchRequest) (*sourcev1.SearchResponse, error) {
	return call[sourcev1.SearchResponse](ctx, s, "Search", req)
}

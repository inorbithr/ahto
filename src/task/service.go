package task

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/inorbithr/ahto/sdk/go"
	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/protocol"
)

// Name is the backend name of the task service in the gateway.
const Name = "task"

// Server is the task service (proto/ahto/task/v1) over a Store.
type Server struct {
	taskv1.UnimplementedTaskServiceServer

	st *Store
	// issues is the issue sync, nil when the node has none.
	issues *IssueSync
	// down says why there is no store, when st is nil.
	down error
	// public is public mode (SetPublic): the tree is the owner's own, so every call is
	// refused.
	public atomic.Bool
	// full says whether the caller of ctx has the full view of the roles (the tasks.write
	// grant, or the owner's own machine with sign-in off). Nil: every caller has it.
	full func(ctx context.Context) bool
	// mayBlob says whether the caller of ctx may have a blob. Nil: every caller may.
	mayBlob func(ctx context.Context, sha string) bool
}

// NewServer serves st. With a nil st every call answers UNAVAILABLE with down: only
// `ahto serve` opens the store, and the file may be held by another process.
func NewServer(st *Store, down error) *Server { return &Server{st: st, down: down} }

// WithIssues gives the server the issue sync that SyncIssues runs.
func (s *Server) WithIssues(y *IssueSync) *Server { s.issues = y; return s }

// WithRoleView sets who sees a role in full: fn is asked with the call's context, and a caller
// it refuses gets the restricted view of GetRole and no role ops from ListHistory, WatchTasks
// or Export. The gateway gives it the grant check; a node with sign-in off has none.
func (s *Server) WithRoleView(fn func(ctx context.Context) bool) *Server { s.full = fn; return s }

func (s *Server) fullRoles(ctx context.Context) bool { return s.full == nil || s.full(ctx) }

// WithBlobView sets who may have a picture that is added to another call's answer (MCPResult): fn is
// asked with the gateway's context, which names the caller. GetBlob itself is judged as a call.
func (s *Server) WithBlobView(fn func(ctx context.Context, sha string) bool) *Server {
	s.mayBlob = fn
	return s
}

// SetPublic turns public mode on or off.
func (s *Server) SetPublic(on bool) { s.public.Store(on) }

// Local is the service for the gateway.
func (s *Server) Local() (protocol.Local, error) {
	files, err := pb.Files()
	if err != nil {
		return protocol.Local{}, err
	}
	return protocol.Local{Name: Name, Desc: &taskv1.TaskService_ServiceDesc, Impl: s, Files: files}, nil
}

// store is the store to call, or why there is none.
func (s *Server) store() (*Store, error) {
	switch {
	case s.public.Load():
		return nil, status.Error(codes.PermissionDenied, "tasks are the owner's own; this gateway is public")
	case s.st == nil:
		msg := "the task store is not open: only `ahto serve` opens it"
		if s.down != nil {
			msg += ": " + s.down.Error()
		}
		return nil, status.Error(codes.Unavailable, msg)
	}
	return s.st, nil
}

// call runs one unary method on the store. A request for short tasks also gets what each
// one waits for.
func call[Q, R any](s *Server, ctx context.Context, req Q, fn func(*Store, context.Context, Q) (R, error)) (R, error) {
	st, err := s.store()
	if err != nil {
		var zero R
		return zero, err
	}
	resp, err := fn(st, ctx, req)
	if v, ok := any(req).(interface{ GetView() taskv1.TaskView }); ok && err == nil {
		// R is a pointer to a response message on every method that has a view.
		err = s.waitsFor(ctx, v.GetView(), any(resp).(proto.Message))
	}
	return resp, err
}

func (s *Server) ListTasks(ctx context.Context, req *taskv1.ListTasksRequest) (*taskv1.ListTasksResponse, error) {
	return call(s, ctx, req, (*Store).ListTasks)
}

// RepositoryOf is the repository id of the task id, "" when it has none; false when the task
// does not exist or the store is not open. The gateway's authorization matches a scoped
// tasks.write grant's glob on this repository, so a grant on a repository holds for that
// repository's tasks (atlas/rfc/0047, D3).
func (s *Server) RepositoryOf(id string) (string, bool) {
	st, err := s.store()
	if err != nil {
		return "", false
	}
	r, err := st.get(context.Background(), id)
	if err != nil || r.Deleted {
		return "", false
	}
	return r.RepositoryID, true
}

// RepositoriesOf is every repository a task is about, by id or identity key: its own, the one of
// its linked issue and those of the tasks above it, removed ones included. The never_share list is
// judged by all of them (atlas/rfc/0062); RepositoryOf stays the one a scoped grant is matched on.
func (s *Server) RepositoriesOf(id string) ([]string, error) {
	st, err := s.store()
	if err != nil {
		return nil, err
	}
	return st.repositoriesOf(id)
}

// repositoriesOf is RepositoriesOf: none for a task the store does not have, an error when it
// cannot be read. The UNION drops an id it has seen, so a loop of parents ends.
func (st *Store) repositoriesOf(id string) ([]string, error) {
	rows, err := st.db.QueryContext(context.Background(), `WITH RECURSIVE up(id) AS (
			SELECT ?::VARCHAR
			UNION
			SELECT t.parent_id FROM tasks t JOIN up ON t.id = up.id WHERE t.parent_id IS NOT NULL
		) SELECT DISTINCT coalesce(t.repository_id, ''), coalesce(t.issue, '') FROM up JOIN tasks t ON t.id = up.id`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var own, issue string
		if err := rows.Scan(&own, &issue); err != nil {
			return nil, err
		}
		if own != "" {
			out = append(out, own)
		}
		if repo, _, ok := splitKey(issue); ok {
			out = append(out, repo)
		}
	}
	return out, rows.Err()
}

func (s *Server) GetTask(ctx context.Context, req *taskv1.GetTaskRequest) (*taskv1.GetTaskResponse, error) {
	return call(s, ctx, req, (*Store).GetTask)
}

func (s *Server) GetTree(ctx context.Context, req *taskv1.GetTreeRequest) (*taskv1.GetTreeResponse, error) {
	return call(s, ctx, req, (*Store).GetTree)
}

func (s *Server) AddTask(ctx context.Context, req *taskv1.AddTaskRequest) (*taskv1.AddTaskResponse, error) {
	if req.GetIssueCreate() && req.GetIssue() != nil {
		return nil, status.Error(codes.InvalidArgument, "issue_create and issue are two ways to set the link: give one")
	}
	resp, err := call(s, ctx, req, (*Store).AddTask)
	if err != nil || !req.GetIssueCreate() {
		return resp, err
	}
	// The task is made whatever happens to the issue; the answer says why there is none.
	out, _, cerr := s.createIssue(ctx, resp.GetTask().GetId())
	if cerr != nil {
		resp.IssueError = sanitize(cerr)
		return resp, nil
	}
	resp.Task = out
	return resp, s.waitsFor(ctx, req.GetView(), resp)
}

// createIssue files the issue of a task on request (IssueSync.Create) and reads the task.
func (s *Server) createIssue(ctx context.Context, id string) (*taskv1.Task, bool, error) {
	st, err := s.store()
	if err != nil {
		return nil, false, err
	}
	if s.issues == nil {
		return nil, false, errors.New("issue filing is off: list the repositories it may touch in tasks.issues.repos")
	}
	_, created, err := s.issues.Create(ctx, id)
	if err != nil {
		return nil, false, err
	}
	ctx, cancel := afterWrite(ctx) // the issue is filed and linked
	defer cancel()
	r, err := st.GetTask(ctx, &taskv1.GetTaskRequest{Id: id})
	return r.GetTask(), created, err
}

func (s *Server) CreateTaskIssue(ctx context.Context, req *taskv1.CreateTaskIssueRequest) (*taskv1.CreateTaskIssueResponse, error) {
	t, created, err := s.createIssue(ctx, req.GetId())
	if err != nil {
		if _, ok := status.FromError(err); ok {
			return nil, err
		}
		return nil, status.Error(codes.FailedPrecondition, sanitize(err))
	}
	resp := &taskv1.CreateTaskIssueResponse{Task: t, Created: created}
	return resp, s.waitsFor(ctx, req.GetView(), resp)
}

func (s *Server) UpdateTask(ctx context.Context, req *taskv1.UpdateTaskRequest) (*taskv1.UpdateTaskResponse, error) {
	return call(s, ctx, req, (*Store).UpdateTask)
}

func (s *Server) MoveTask(ctx context.Context, req *taskv1.MoveTaskRequest) (*taskv1.MoveTaskResponse, error) {
	return call(s, ctx, req, (*Store).MoveTask)
}

func (s *Server) SetState(ctx context.Context, req *taskv1.SetStateRequest) (*taskv1.SetStateResponse, error) {
	return call(s, ctx, req, (*Store).SetState)
}

func (s *Server) AddLink(ctx context.Context, req *taskv1.AddLinkRequest) (*taskv1.AddLinkResponse, error) {
	return call(s, ctx, req, (*Store).AddLink)
}

func (s *Server) RemoveLink(ctx context.Context, req *taskv1.RemoveLinkRequest) (*taskv1.RemoveLinkResponse, error) {
	return call(s, ctx, req, (*Store).RemoveLink)
}

func (s *Server) AddComment(ctx context.Context, req *taskv1.AddCommentRequest) (*taskv1.AddCommentResponse, error) {
	return call(s, ctx, req, (*Store).AddComment)
}

func (s *Server) RemoveTask(ctx context.Context, req *taskv1.RemoveTaskRequest) (*taskv1.RemoveTaskResponse, error) {
	return call(s, ctx, req, (*Store).RemoveTask)
}

func (s *Server) ListHistory(ctx context.Context, req *taskv1.ListHistoryRequest) (*taskv1.ListHistoryResponse, error) {
	resp, err := call(s, ctx, req, (*Store).ListHistory)
	if err == nil && !s.fullRoles(ctx) {
		resp.Ops = withoutRoleOps(resp.Ops)
	}
	return resp, err
}

func (s *Server) ListNext(ctx context.Context, req *taskv1.ListNextRequest) (*taskv1.ListNextResponse, error) {
	return call(s, ctx, req, (*Store).ListNext)
}

func (s *Server) Export(ctx context.Context, req *taskv1.ExportRequest) (*taskv1.ExportResponse, error) {
	resp, err := call(s, ctx, req, (*Store).Export)
	if err == nil && !s.fullRoles(ctx) {
		resp.Export.Ops = withoutRoleOps(resp.Export.Ops)
	}
	return resp, err
}

func (s *Server) Import(ctx context.Context, req *taskv1.ImportRequest) (*taskv1.ImportResponse, error) {
	return call(s, ctx, req, (*Store).Import)
}

func (s *Server) WatchTasks(req *taskv1.WatchTasksRequest, stream grpc.ServerStreamingServer[taskv1.WatchTasksResponse]) error {
	st, err := s.store()
	if err != nil {
		return err
	}
	full := s.fullRoles(stream.Context())
	return st.Watch(stream.Context(), req, func(m *taskv1.WatchTasksResponse) error {
		if !full && isRoleOp(m.GetOp()) {
			return nil
		}
		return stream.Send(m)
	})
}

func (s *Server) PlanTasks(ctx context.Context, req *taskv1.PlanTasksRequest) (*taskv1.PlanTasksResponse, error) {
	return call(s, ctx, req, (*Store).PlanTasks)
}

func (s *Server) GetChain(ctx context.Context, req *taskv1.GetChainRequest) (*taskv1.GetChainResponse, error) {
	return call(s, ctx, req, (*Store).GetChain)
}

func (s *Server) ListLate(ctx context.Context, req *taskv1.ListLateRequest) (*taskv1.ListLateResponse, error) {
	return call(s, ctx, req, (*Store).ListLate)
}

func (s *Server) SyncIssues(ctx context.Context, req *taskv1.SyncIssuesRequest) (*taskv1.SyncIssuesResponse, error) {
	if _, err := s.store(); err != nil {
		return nil, err
	}
	if s.issues == nil {
		return nil, status.Error(codes.FailedPrecondition, "the issue sync is off: list the repositories it may touch in tasks.issues.repos")
	}
	return s.issues.Pass(ctx, req.GetTaskId())
}

// roleWrite refuses a caller that has no unscoped tasks.write: a role has no repository for a
// repository-scoped grant to match.
func (s *Server) roleWrite(ctx context.Context) error {
	if !s.fullRoles(ctx) {
		return status.Error(codes.PermissionDenied, "a role needs the tasks.write grant for every repository: a grant scoped to repositories does not reach it")
	}
	return nil
}

func (s *Server) ClaimRole(ctx context.Context, req *taskv1.ClaimRoleRequest) (*taskv1.ClaimRoleResponse, error) {
	if err := s.roleWrite(ctx); err != nil {
		return nil, err
	}
	return call(s, ctx, req, (*Store).ClaimRole)
}

func (s *Server) ReleaseRole(ctx context.Context, req *taskv1.ReleaseRoleRequest) (*taskv1.ReleaseRoleResponse, error) {
	if err := s.roleWrite(ctx); err != nil {
		return nil, err
	}
	return call(s, ctx, req, (*Store).ReleaseRole)
}

func (s *Server) TakeOverRole(ctx context.Context, req *taskv1.TakeOverRoleRequest) (*taskv1.TakeOverRoleResponse, error) {
	if err := s.roleWrite(ctx); err != nil {
		return nil, err
	}
	return call(s, ctx, req, (*Store).TakeOverRole)
}

func (s *Server) NoteRole(ctx context.Context, req *taskv1.NoteRoleRequest) (*taskv1.NoteRoleResponse, error) {
	if err := s.roleWrite(ctx); err != nil {
		return nil, err
	}
	return call(s, ctx, req, (*Store).NoteRole)
}

func (s *Server) ForgetRoleNotes(ctx context.Context, req *taskv1.ForgetRoleNotesRequest) (*taskv1.ForgetRoleNotesResponse, error) {
	if err := s.roleWrite(ctx); err != nil {
		return nil, err
	}
	return call(s, ctx, req, (*Store).ForgetRoleNotes)
}

func (s *Server) GetRole(ctx context.Context, req *taskv1.GetRoleRequest) (*taskv1.GetRoleResponse, error) {
	st, err := s.store()
	if err != nil {
		return nil, err
	}
	return st.getRole(ctx, req, s.fullRoles(ctx))
}

// isRoleOp says whether an op is an event of a role: a task id never holds a slash.
func isRoleOp(o *taskv1.Op) bool { return strings.Contains(o.GetTaskId(), "/") }

// withoutRoleOps is ops less the events of roles.
func withoutRoleOps(ops []*taskv1.Op) []*taskv1.Op {
	return slices.DeleteFunc(slices.Clone(ops), isRoleOp)
}

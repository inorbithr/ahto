package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/inorbithr/ahto/sdk/go"
	artifactv1 "github.com/inorbithr/ahto/sdk/go/ahto/artifact/v1"
	"github.com/inorbithr/ahto/src/internal/paging"
	"github.com/inorbithr/ahto/src/protocol"
)

// ArtifactName is the backend name of the artifact service in the gateway.
const ArtifactName = "artifact"

// ArtifactServer is the artifact service (proto/ahto/artifact/v1) over the task Store: the
// artifacts are more kinds of the same op log (atlas/rfc/0066, phase 2). It shares its
// Server's store, public mode and refusals, so the two services open, close and refuse
// together. Its grants are the gateway's: every write declares tasks.write and every read
// read, so a caller without the grant never gets here.
type ArtifactServer struct {
	artifactv1.UnimplementedArtifactServiceServer
	s *Server
}

// Artifacts is the artifact service of this server's store.
func (s *Server) Artifacts() *ArtifactServer { return &ArtifactServer{s: s} }

// ArtifactRepositoriesOf is every repository an artifact is about: those of its project
// (RepositoriesOf), a removed artifact included.
func (s *Server) ArtifactRepositoriesOf(id string) ([]string, error) {
	st, err := s.store()
	if err != nil {
		return nil, err
	}
	var project string
	err = st.db.QueryRowContext(context.Background(), `SELECT project FROM artifacts WHERE id = ?`, id).Scan(&project)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return st.repositoriesOf(project)
}

// BlobBarred says whether blob sha is kept from a caller for a barred project's sake: a project with
// a barred repository holds it, and the open projects alone do not give it to the caller: one of them
// was sent its bytes, and one of them, the same or another, shows it to the caller. A barred project
// answers neither check. A version alone does not count as holding the bytes: it can name a hash whose bytes its
// writer never had. A caller who does not see private artifacts (private false, the rule of GetBlob)
// is shown a blob by a network-chain version of a non-private artifact. A blob nobody holds is not
// barred, the store answers for it; one whose holders cannot be read is.
func (s *Server) BlobBarred(sha string, private bool, barred func(repo string) bool) bool {
	st, err := s.store()
	if err != nil {
		return true
	}
	holders, err := st.blobHolders(sha)
	if err != nil {
		return true
	}
	var held, sent, shown bool
	for _, h := range holders {
		repos, err := st.repositoriesOf(h.project)
		switch {
		case err != nil:
			return true
		case slices.ContainsFunc(repos, barred):
			held = true
		default:
			sent, shown = sent || h.uploaded, shown || private || h.shared
			if sent && shown {
				return false
			}
		}
	}
	return held
}

type blobHolder struct {
	project  string
	uploaded bool // its caller sent the bytes; false: only a version names them
	shared   bool // a network-chain version of a non-private artifact names it
}

// blobHolders is every project that holds blob sha, the ones that were sent it and show it first.
func (st *Store) blobHolders(sha string) ([]blobHolder, error) {
	rows, err := st.db.QueryContext(context.Background(), `SELECT project, bool_or(uploaded) AS up, bool_or(shared) AS sh FROM (
		SELECT b.project, false AS uploaded, coalesce(NOT a.private AND o.network <> '', false) AS shared
			FROM artifact_blobs b LEFT JOIN artifacts a ON a.id = b.artifact_id LEFT JOIN task_ops o ON o.op_id = b.version_id WHERE b.sha256 = ?1
		UNION ALL SELECT project, true, false FROM artifact_blob_files WHERE sha256 = ?1) GROUP BY project ORDER BY up DESC, sh DESC`, sha)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []blobHolder
	for rows.Next() {
		var h blobHolder
		if err := rows.Scan(&h.project, &h.uploaded, &h.shared); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// Local is the service for the gateway.
func (a *ArtifactServer) Local() (protocol.Local, error) {
	files, err := pb.Files()
	if err != nil {
		return protocol.Local{}, err
	}
	return protocol.Local{Name: ArtifactName, Desc: &artifactv1.ArtifactService_ServiceDesc, Impl: a, Files: files}, nil
}

// store is the store to call, or why there is none: a public gateway refuses every call.
func (a *ArtifactServer) store() (*Store, error) {
	st, err := a.s.store()
	if status.Code(err) == codes.PermissionDenied {
		return nil, status.Error(codes.PermissionDenied, "artifacts are the owner's own; this gateway is public")
	}
	return st, err
}

// write checks and writes one artifact op and answers it.
func (a *ArtifactServer) write(ctx context.Context, id, kind string, b *ArtifactBody) (*artifactv1.ArtifactOp, error) {
	st, err := a.store()
	if err != nil {
		return nil, err
	}
	o, err := st.WriteArtifactOp(ctx, id, kind, b)
	if err != nil {
		return nil, err
	}
	return opProto(o), nil
}

func (a *ArtifactServer) CreateArtifact(ctx context.Context, req *artifactv1.CreateArtifactRequest) (*artifactv1.CreateArtifactResponse, error) {
	b := &ArtifactBody{Project: req.GetProject(), Title: req.GetTitle(), Kind: req.GetKind()}
	if req.GetPrivate() {
		b.Private = new(true)
	}
	op, err := a.write(ctx, "", kindCreate, b)
	if err != nil {
		return nil, err
	}
	art, err := a.get(ctx, op.GetArtifactId())
	return &artifactv1.CreateArtifactResponse{Artifact: art, Op: op}, err
}

func (a *ArtifactServer) get(ctx context.Context, id string) (*artifactv1.Artifact, error) {
	st, err := a.store()
	if err != nil {
		return nil, err
	}
	art, err := st.GetArtifact(ctx, id, a.s.fullRoles(ctx))
	if err != nil {
		return nil, err
	}
	return artifactProto(art), nil
}

func (a *ArtifactServer) GetArtifact(ctx context.Context, req *artifactv1.GetArtifactRequest) (*artifactv1.GetArtifactResponse, error) {
	art, err := a.get(ctx, req.GetId())
	if err != nil {
		return nil, err
	}
	return &artifactv1.GetArtifactResponse{Artifact: art}, nil
}

func (a *ArtifactServer) ListArtifacts(ctx context.Context, req *artifactv1.ListArtifactsRequest) (*artifactv1.ListArtifactsResponse, error) {
	st, err := a.store()
	if err != nil {
		return nil, err
	}
	size, offset, err := paging.Args(req, 200, 1000)
	if err != nil {
		return nil, err
	}
	all, err := st.ListArtifacts(ctx, req.GetProject(), req.GetIncludeRemoved(), a.s.fullRoles(ctx))
	if err != nil {
		return nil, err
	}
	resp := &artifactv1.ListArtifactsResponse{Total: int32(len(all)), NextPageToken: paging.Next(req, offset, size, len(all))}
	page := paging.Slice(all, offset, size)
	ids := make([]string, len(page))
	for i, it := range page {
		ids[i] = it.ID
	}
	heads, err := st.ArtifactHeads(ctx, a.s.fullRoles(ctx), ids...) // the page's heads, in one query
	if err != nil {
		return nil, err
	}
	for _, it := range page {
		it.Heads = heads[it.ID]
		resp.Artifacts = append(resp.Artifacts, artifactProto(it))
	}
	return resp, nil
}

func (a *ArtifactServer) RetitleArtifact(ctx context.Context, req *artifactv1.RetitleArtifactRequest) (*artifactv1.RetitleArtifactResponse, error) {
	op, err := a.write(ctx, req.GetId(), kindRetitle, &ArtifactBody{Title: req.GetTitle()})
	return &artifactv1.RetitleArtifactResponse{Op: op}, err
}

func (a *ArtifactServer) SetArtifactPrivate(ctx context.Context, req *artifactv1.SetArtifactPrivateRequest) (*artifactv1.SetArtifactPrivateResponse, error) {
	op, err := a.write(ctx, req.GetId(), kindPrivate, &ArtifactBody{Private: new(req.GetPrivate())})
	return &artifactv1.SetArtifactPrivateResponse{Op: op}, err
}

func (a *ArtifactServer) RemoveArtifact(ctx context.Context, req *artifactv1.RemoveArtifactRequest) (*artifactv1.RemoveArtifactResponse, error) {
	op, err := a.write(ctx, req.GetId(), kindRemove, nil)
	return &artifactv1.RemoveArtifactResponse{Op: op}, err
}

func (a *ArtifactServer) AddVersion(ctx context.Context, req *artifactv1.AddVersionRequest) (*artifactv1.AddVersionResponse, error) {
	b := &ArtifactBody{Parents: req.GetParents(), Note: req.GetNote()}
	switch body := req.GetBody().(type) {
	case *artifactv1.AddVersionRequest_Picture:
		raw, err := json.Marshal(body.Picture.AsMap())
		if err != nil {
			return nil, refuse(CodeBadPicture, "%v", err)
		}
		b.Picture = raw
	case *artifactv1.AddVersionRequest_Blob:
		b.Blob = blobBody(body.Blob)
	case *artifactv1.AddVersionRequest_Code:
		c := body.Code
		b.Code = &CodeBody{Lang: c.GetLang(), Source: c.GetSource(), Contract: c.GetContract(), Asks: c.GetAsks(), ViewKind: c.GetViewKind()}
		if c.GetBlob() != nil {
			b.Code.Blob = blobBody(c.GetBlob())
		}
	case *artifactv1.AddVersionRequest_Site:
		s := &SiteBody{Entry: body.Site.GetEntry()}
		for _, f := range body.Site.GetFiles() {
			s.Files = append(s.Files, SiteFile{Path: f.GetPath(), Blob: *blobBody(f.GetBlob())})
		}
		b.Site = s
	}
	op, err := a.write(ctx, req.GetId(), kindVersion, b)
	return &artifactv1.AddVersionResponse{Op: op}, err
}

func blobBody(r *artifactv1.BlobRef) *BlobRef {
	return &BlobRef{SHA256: r.GetSha256(), Bytes: r.GetBytes(), MediaType: r.GetMediaType()}
}

func (a *ArtifactServer) AddComment(ctx context.Context, req *artifactv1.AddCommentRequest) (*artifactv1.AddCommentResponse, error) {
	b := &ArtifactBody{Version: req.GetVersionId(), Text: req.GetText(), ReplyTo: req.GetReplyTo(), Via: req.GetVia(), DeviceID: req.GetDeviceId()}
	if e := req.GetElement(); e != nil {
		b.Element = &ArtifactElement{Kind: e.GetKind(), ID: e.GetId()}
	}
	op, err := a.write(ctx, req.GetId(), kindComment, b)
	return &artifactv1.AddCommentResponse{Op: op}, err
}

func (a *ArtifactServer) ResolveComment(ctx context.Context, req *artifactv1.ResolveCommentRequest) (*artifactv1.ResolveCommentResponse, error) {
	op, err := a.write(ctx, req.GetId(), kindResolve, &ArtifactBody{Comment: req.GetCommentId(), Resolved: new(req.GetResolved())})
	return &artifactv1.ResolveCommentResponse{Op: op}, err
}

func (a *ArtifactServer) ApproveVersion(ctx context.Context, req *artifactv1.ApproveVersionRequest) (*artifactv1.ApproveVersionResponse, error) {
	b := &ArtifactBody{Version: req.GetVersionId(), Verdict: req.GetVerdict(), Budget: req.Budget,
		Shadow: &Shadow{Events: req.GetShadowEvents(), Digest: req.GetShadowDigest(), Changed: req.GetShadowChanged()}}
	op, err := a.write(ctx, req.GetId(), kindApprove, b)
	return &artifactv1.ApproveVersionResponse{Op: op}, err
}

func (a *ArtifactServer) CosignVersion(ctx context.Context, req *artifactv1.CosignVersionRequest) (*artifactv1.CosignVersionResponse, error) {
	op, err := a.write(ctx, req.GetId(), kindCosign, &ArtifactBody{Version: req.GetVersionId()})
	return &artifactv1.CosignVersionResponse{Op: op}, err
}

func (a *ArtifactServer) SetArtifactRole(ctx context.Context, req *artifactv1.SetArtifactRoleRequest) (*artifactv1.SetArtifactRoleResponse, error) {
	op, err := a.write(ctx, req.GetId(), kindRole, &ArtifactBody{Member: req.GetMember(), Role: req.GetRole()})
	return &artifactv1.SetArtifactRoleResponse{Op: op}, err
}

func (a *ArtifactServer) SetMigrateFloor(ctx context.Context, req *artifactv1.SetMigrateFloorRequest) (*artifactv1.SetMigrateFloorResponse, error) {
	op, err := a.write(ctx, req.GetId(), kindMigrateFlr, &ArtifactBody{Contract: new(req.GetContract()), OverrideReason: req.GetOverrideReason()})
	return &artifactv1.SetMigrateFloorResponse{Op: op}, err
}

// page is the store and the page window of a read of an artifact's children; the store read
// checks that the artifact exists and that the caller may see it.
func (a *ArtifactServer) page(req paging.Request) (st *Store, size, offset int, err error) {
	if st, err = a.store(); err != nil {
		return nil, 0, 0, err
	}
	size, offset, err = paging.Args(req, 200, 1000)
	return st, size, offset, err
}

func (a *ArtifactServer) ListVersions(ctx context.Context, req *artifactv1.ListVersionsRequest) (*artifactv1.ListVersionsResponse, error) {
	st, size, offset, err := a.page(req)
	if err != nil {
		return nil, err
	}
	all, err := st.ListArtifactVersions(ctx, req.GetId(), a.s.fullRoles(ctx))
	if err != nil {
		return nil, err
	}
	resp := &artifactv1.ListVersionsResponse{Total: int32(len(all)), NextPageToken: paging.Next(req, offset, size, len(all))}
	for _, v := range paging.Slice(all, offset, size) {
		resp.Versions = append(resp.Versions, versionProto(v))
	}
	return resp, nil
}

func (a *ArtifactServer) ListComments(ctx context.Context, req *artifactv1.ListCommentsRequest) (*artifactv1.ListCommentsResponse, error) {
	st, size, offset, err := a.page(req)
	if err != nil {
		return nil, err
	}
	all, err := st.ListArtifactComments(ctx, req.GetId(), a.s.fullRoles(ctx))
	if err != nil {
		return nil, err
	}
	resp := &artifactv1.ListCommentsResponse{Total: int32(len(all)), NextPageToken: paging.Next(req, offset, size, len(all))}
	for _, c := range paging.Slice(all, offset, size) {
		resp.Comments = append(resp.Comments, commentProto(c))
	}
	return resp, nil
}

func (a *ArtifactServer) ListArtifactOps(ctx context.Context, req *artifactv1.ListArtifactOpsRequest) (*artifactv1.ListArtifactOpsResponse, error) {
	st, size, offset, err := a.page(req)
	if err != nil {
		return nil, err
	}
	all, err := st.ListArtifactOps(ctx, req.GetId(), a.s.fullRoles(ctx))
	if err != nil {
		return nil, err
	}
	resp := &artifactv1.ListArtifactOpsResponse{Total: int32(len(all)), NextPageToken: paging.Next(req, offset, size, len(all))}
	for _, o := range paging.Slice(all, offset, size) {
		resp.Ops = append(resp.Ops, opProto(o))
	}
	return resp, nil
}

// WatchArtifacts streams the applied artifact ops. The grant is read (the gateway checks it).
// A private artifact's ops are streamed only to a caller who may write unscoped, the view
// that sees a role in full: a reader sees what peers see.
func (a *ArtifactServer) WatchArtifacts(req *artifactv1.WatchArtifactsRequest, stream grpc.ServerStreamingServer[artifactv1.WatchArtifactsResponse]) error {
	st, err := a.store()
	if err != nil {
		return err
	}
	private := a.s.fullRoles(stream.Context())
	return st.WatchArtifacts(stream.Context(), req.GetProject(), req.GetArtifact(), req.GetAfterHlc(), req.GetKinds(), private, func(o *ArtifactOp) error {
		return stream.Send(&artifactv1.WatchArtifactsResponse{Op: opProto(o)})
	})
}

func artifactProto(a *Artifact) *artifactv1.Artifact {
	return &artifactv1.Artifact{Id: a.ID, Project: a.Project, Kind: a.Kind, Title: a.Title, Private: a.Private, Removed: a.Removed,
		CreatedAt: timestamppb.New(a.CreatedAt), CreatedBy: a.CreatedBy, Versions: int32(a.Versions), Comments: int32(a.Comments), Heads: a.Heads}
}

func opProto(o *ArtifactOp) *artifactv1.ArtifactOp {
	return &artifactv1.ArtifactOp{Id: o.ID, Kind: o.Kind, Peer: o.Peer, Hlc: o.HLC, ArtifactId: o.ArtifactID, Body: o.Body, PrevHash: o.PrevHash, Local: o.Local}
}

func versionProto(v *ArtifactVersion) *artifactv1.ArtifactVersion {
	out := &artifactv1.ArtifactVersion{Id: v.ID, ArtifactId: v.ArtifactID, N: v.N, Author: v.Author, Parents: v.Parents, BodyKind: v.BodyKind, Note: v.Note, Hlc: v.HLC}
	var m map[string]any
	if json.Unmarshal(v.Body, &m) == nil {
		out.Body, _ = structpb.NewStruct(m)
	}
	return out
}

func commentProto(c *ArtifactComment) *artifactv1.ArtifactComment {
	out := &artifactv1.ArtifactComment{Id: c.ID, ArtifactId: c.ArtifactID, VersionId: c.VersionID, Text: c.Text, ReplyTo: c.ReplyTo,
		Via: c.Via, DeviceId: c.DeviceID, Author: c.Author, Resolved: c.Resolved, Hlc: c.HLC}
	if kind, id, ok := strings.Cut(c.Element, ":"); ok {
		out.Element = &artifactv1.Element{Kind: kind, Id: id}
	}
	return out
}

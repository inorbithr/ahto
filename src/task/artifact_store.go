package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/internal/ulid"
	"github.com/inorbithr/ahto/src/picture"
)

// Artifact is an artifact as the view holds it.
type Artifact struct {
	ID, Project, Kind, Title string
	Private, Removed         bool
	CreatedAt                time.Time
	CreatedBy                string
	Versions, Comments       int
	// Heads are the versions no other version names as a parent: two writers make two.
	Heads []string
}

// ArtifactVersion is one immutable version.
type ArtifactVersion struct {
	ID, ArtifactID string
	N              int64
	Author         string
	Parents        []string
	BodyKind       string // picture, blob, code or site
	Body           json.RawMessage
	Note, HLC      string
}

// ArtifactComment is a comment with its resolved flag.
type ArtifactComment struct {
	ID, ArtifactID, VersionID, Element, Text, ReplyTo, Via, DeviceID, Author string
	Resolved                                                                 bool
	HLC                                                                      string
}

// ArtifactOp is an artifact op as the log holds it; Local says it is on the node-local chain.
type ArtifactOp struct {
	ID, Kind, Peer, HLC, ArtifactID, Body, PrevHash string
	Local                                           bool
}

func (o *op) artifactOp() *ArtifactOp {
	return &ArtifactOp{ID: o.ID, Kind: o.Kind, Peer: o.Peer, HLC: o.HLC, ArtifactID: o.Task, Body: o.Body, PrevHash: o.PrevHash, Local: o.Network == ""}
}

// WriteArtifactOp checks the body of an artifact op, signs it into the chain it belongs to
// and applies it. For artifact.create, id is ignored: the artifact gets a new id. A private
// artifact's ops (decided by its state before the op, or by the body of its create) go to
// the node-local chain and never to the network chain.
func (st *Store) WriteArtifactOp(ctx context.Context, id, kind string, b *ArtifactBody) (*ArtifactOp, error) {
	if err := writableKind(kind); err != nil {
		return nil, err
	}
	if b == nil {
		b = &ArtifactBody{}
	}
	if err := b.validate(kind, st.limits); err != nil {
		return nil, err
	}
	var out *op
	err := st.write(ctx, func(w *writer) error {
		var private bool
		if kind == kindCreate {
			if err := w.checkCreate(b); err != nil {
				return err
			}
			id, private = ulid.New(time.Now()), b.Private != nil && *b.Private
		} else {
			a, err := w.artifact(id)
			if err != nil {
				return err
			}
			private = a.Private
			if err := w.checkState(a, kind, b); err != nil {
				return err
			}
		}
		raw, err := b.marshal(st.limits)
		if err != nil {
			return err
		}
		o := &op{Task: id, Kind: kind, Body: raw, Scope: scopeArtifact + id}
		if !private {
			o.Network = st.network
		}
		if o, err = st.seal(o); err != nil {
			return err
		}
		if err := insertOp(w.ctx, w.tx, o); err != nil {
			return err
		}
		if err := applyArtifact(w.ctx, w.tx, o, b); err != nil {
			return err
		}
		w.ops = append(w.ops, o)
		out = o
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out.artifactOp(), nil
}

// artifact is the artifact when it exists and is not removed.
func (w *writer) artifact(id string) (*Artifact, error) {
	a, err := queryArtifact(w.ctx, w.tx, id, true)
	if errors.Is(err, sql.ErrNoRows) || err == nil && a.Removed {
		return nil, notFoundArtifact(id)
	}
	return a, err
}

// checkCreate checks what a new artifact needs: its project is a live root task, with room.
func (w *writer) checkCreate(b *ArtifactBody) error {
	p, err := w.live(b.Project)
	if err != nil {
		return err
	}
	if p == nil || p.ParentID != "" {
		return invalid("project %q is not a project (a root task)", b.Project)
	}
	n, err := count(w, `SELECT count(*) FROM artifacts WHERE project = ? AND NOT deleted`, b.Project)
	if err != nil {
		return err
	}
	if n >= w.st.limits.Artifacts {
		return refuse(CodeTooManyArtifact, "project %s has %d artifacts, the most allowed", b.Project, n)
	}
	return nil
}

func count(w *writer, q string, args ...any) (n int, err error) {
	err = w.tx.QueryRowContext(w.ctx, q, args...).Scan(&n)
	return
}

// checkState checks a body against the artifact it is written to: kind fit, parents,
// version and comment ids, element, and the counts.
func (w *writer) checkState(a *Artifact, kind string, b *ArtifactBody) error {
	lim := w.st.limits
	switch kind {
	case kindVersion:
		if a.Versions >= lim.Versions {
			return refuse(CodeTooManyVersions, "artifact %s has %d versions, the most allowed", a.ID, a.Versions)
		}
		if !versionFits(a.Kind, b) {
			return refuse(CodeBadBody, "a %s artifact takes %s", a.Kind, bodyKinds2[a.Kind])
		}
		for _, p := range b.Parents {
			if ok, err := w.has(`SELECT count(*) FROM artifact_versions WHERE id = ? AND artifact_id = ?`, p, a.ID); err != nil || !ok {
				return errOr(err, refuse(CodeBadVersion, "parent %q is not a version of this artifact", p))
			}
		}
		n, err := count(w, `SELECT count(*) FROM artifact_versions WHERE artifact_id = ? AND author = ?`, a.ID, w.st.peer)
		if err != nil {
			return err
		}
		b.N = int64(n) + 1
		return w.checkBlobs(a, b.blobs())
	case kindComment:
		if a.Comments >= lim.Comments {
			return refuse(CodeTooManyComments, "artifact %s has %d comments, the most allowed", a.ID, a.Comments)
		}
		return w.checkComment(a, b)
	case kindResolve:
		if ok, err := w.has(`SELECT count(*) FROM artifact_comments WHERE id = ? AND artifact_id = ?`, b.Comment, a.ID); err != nil || !ok {
			return errOr(err, refuse(CodeBadBody, "comment %q is not a comment of this artifact", b.Comment))
		}
	case kindApprove, kindCosign:
		if ok, err := w.has(`SELECT count(*) FROM artifact_versions WHERE id = ? AND artifact_id = ?`, b.Version, a.ID); err != nil || !ok {
			return errOr(err, refuse(CodeBadVersion, "version %q is not a version of this artifact", b.Version))
		}
	}
	return nil
}

// bodyKinds2 says what each artifact kind takes, for the refusal.
var bodyKinds2 = map[string]string{"picture": "a picture or an application/json blob", "image": "an image or video blob", "code": "a code or site body"}

// versionFits says whether a version body suits the artifact's kind.
func versionFits(kind string, b *ArtifactBody) bool {
	switch kind {
	case "picture":
		return len(b.Picture) > 0 || b.Blob != nil && b.Blob.MediaType == "application/json"
	case "image":
		return b.Blob != nil && (slices.Contains(rasterTypes, b.Blob.MediaType) || b.Blob.MediaType == "video/mp4")
	default:
		return b.Code != nil || b.Site != nil
	}
}

func errOr(err, otherwise error) error {
	if err != nil {
		return err
	}
	return otherwise
}

func (w *writer) has(q string, args ...any) (bool, error) {
	n, err := count(w, q, args...)
	return n > 0, err
}

// checkBlobs holds the blobs a version names to the per-artifact and per-project caps. A blob
// already named in the artifact or the project is not counted twice.
func (w *writer) checkBlobs(a *Artifact, refs []BlobRef) error {
	if len(refs) == 0 {
		return nil
	}
	rows, err := w.tx.QueryContext(w.ctx, `SELECT sha256, any_value(bytes), bool_or(artifact_id = ?) FROM artifact_blobs WHERE project = ? GROUP BY sha256`, a.ID, a.Project)
	if err != nil {
		return err
	}
	inProject := map[string]bool{} // sha256 -> already in this artifact
	var inProj int64
	for rows.Next() {
		var sha string
		var n int64
		var here bool
		if err := rows.Scan(&sha, &n, &here); err != nil {
			return errors.Join(err, rows.Close())
		}
		inProject[sha] = here
		inProj += n
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	inArt := 0
	for _, here := range inProject {
		if here {
			inArt++
		}
	}
	for _, r := range refs {
		here, known := inProject[r.SHA256]
		if !known {
			inProj += r.Bytes
		}
		if !here {
			inArt++
		}
		inProject[r.SHA256] = true
	}
	if inArt > w.st.limits.Blobs {
		return refuse(CodeTooManyBlobs, "artifact %s would hold %d blobs, the most allowed", a.ID, inArt)
	}
	if inProj > w.st.limits.Project {
		return refuse(CodeProjectFull, "project %s would hold %d blob bytes, the most allowed", a.Project, inProj)
	}
	return nil
}

// checkComment checks the version and the element a comment is about against the stored picture.
func (w *writer) checkComment(a *Artifact, b *ArtifactBody) error {
	var kind string
	var body string
	err := w.tx.QueryRowContext(w.ctx, `SELECT body_kind, CAST(body AS VARCHAR) FROM artifact_versions WHERE id = ? AND artifact_id = ?`, b.Version, a.ID).Scan(&kind, &body)
	if errors.Is(err, sql.ErrNoRows) {
		return refuse(CodeBadVersion, "version %q is not a version of this artifact", b.Version)
	}
	if err != nil {
		return err
	}
	if b.ReplyTo != "" {
		if ok, err := w.has(`SELECT count(*) FROM artifact_comments WHERE id = ? AND artifact_id = ?`, b.ReplyTo, a.ID); err != nil || !ok {
			return errOr(err, refuse(CodeBadBody, "reply_to %q is not a comment of this artifact", b.ReplyTo))
		}
	}
	if b.Element == nil {
		return nil
	}
	if kind != "picture" {
		return refuse(CodeBadElement, "only a picture version has elements")
	}
	p, err := picture.Parse([]byte(body))
	if err != nil {
		return err
	}
	if !hasElement(p, b.Element) {
		return refuse(CodeBadElement, "the version has no %s %q", b.Element.Kind, b.Element.ID)
	}
	return nil
}

func hasElement(p *picture.Picture, e *ArtifactElement) bool {
	if e.Kind == "node" {
		return slices.ContainsFunc(p.Nodes, func(n picture.Node) bool { return n.ID == e.ID }) ||
			slices.ContainsFunc(p.Participants, func(n picture.Participant) bool { return n.ID == e.ID })
	}
	return slices.ContainsFunc(p.Edges, func(x picture.Edge) bool { return x.From+"->"+x.To == e.ID })
}

// setNetTitle records the title a peer holds: that of an op on the network chain, the last by
// clock reading winning, as for the title.
func setNetTitle(ctx context.Context, x execer, o *op, b *ArtifactBody) error {
	if o.Network == "" {
		return nil
	}
	_, err := x.ExecContext(ctx, `UPDATE artifacts SET net_title = ?, net_title_hlc = ? WHERE id = ? AND net_title_hlc <= ?`, b.Title, o.HLC, o.Task, o.HLC)
	return err
}

func notFoundArtifact(id string) error { return status.Errorf(codes.NotFound, "no artifact %q", id) }

// applyArtifact changes the artifact tables as the op says. It is the one meaning of an
// artifact op: a write applies the op it appends, and a rebuild replays the log in order.
// Last change wins per field, by the op's clock reading.
func applyArtifact(ctx context.Context, x execer, o *op, b *ArtifactBody) error {
	at := hlcTime(o.HLC)
	var err error
	switch o.Kind {
	case kindCreate:
		_, err = x.ExecContext(ctx, `INSERT OR IGNORE INTO artifacts (id, project, kind, title, title_hlc, private, private_hlc, deleted, created_at, created_by)
			VALUES (?, ?, ?, ?, ?, ?, ?, false, ?, ?)`,
			o.Task, b.Project, b.Kind, b.Title, o.HLC, b.Private != nil && *b.Private, o.HLC, at, o.Peer)
		if err == nil {
			err = setNetTitle(ctx, x, o, b)
		}
	case kindRetitle:
		if _, err = x.ExecContext(ctx, `UPDATE artifacts SET title = ?, title_hlc = ? WHERE id = ? AND title_hlc <= ?`, b.Title, o.HLC, o.Task, o.HLC); err == nil {
			err = setNetTitle(ctx, x, o, b)
		}
	case kindPrivate:
		_, err = x.ExecContext(ctx, `UPDATE artifacts SET private = ?, private_hlc = ? WHERE id = ? AND private_hlc <= ?`, *b.Private, o.HLC, o.Task, o.HLC)
	case kindRemove:
		_, err = x.ExecContext(ctx, `UPDATE artifacts SET deleted = true WHERE id = ?`, o.Task)
	case kindResolve:
		_, err = x.ExecContext(ctx, `UPDATE artifact_comments SET resolved = ?, resolved_hlc = ? WHERE id = ? AND resolved_hlc <= ?`, *b.Resolved, o.HLC, b.Comment, o.HLC)
	case kindComment:
		el := ""
		if b.Element != nil {
			el = b.Element.Kind + ":" + b.Element.ID
		}
		_, err = x.ExecContext(ctx, `INSERT OR IGNORE INTO artifact_comments (id, artifact_id, version_id, element, text, reply_to, via, device_id, author, resolved, resolved_hlc, hlc, on_chain)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, false, '', ?, ?)`,
			o.ID, o.Task, b.Version, el, b.Text, b.ReplyTo, b.Via, b.DeviceID, o.Peer, o.HLC, o.Network != "")
	case kindVersion:
		err = applyVersion(ctx, x, o, b)
	}
	return err
}

func applyVersion(ctx context.Context, x execer, o *op, b *ArtifactBody) error {
	kind, body := "picture", b.Picture
	switch {
	case b.Blob != nil:
		kind = "blob"
		body, _ = json.Marshal(b.Blob)
	case b.Code != nil:
		kind = "code"
		body, _ = json.Marshal(b.Code)
	case b.Site != nil:
		kind = "site"
		body, _ = json.Marshal(b.Site)
	}
	if _, err := x.ExecContext(ctx, `INSERT OR IGNORE INTO artifact_versions (id, artifact_id, n, author, parents, body_kind, body, note, hlc, on_chain)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		o.ID, o.Task, b.N, o.Peer, list(b.Parents), kind, string(body), b.Note, o.HLC, o.Network != ""); err != nil {
		return err
	}
	for _, r := range b.blobs() {
		if _, err := x.ExecContext(ctx, `INSERT INTO artifact_blobs SELECT ?, ?, project, ?, ?, ? FROM artifacts WHERE id = ?`,
			o.ID, o.Task, r.SHA256, r.Bytes, r.MediaType, o.Task); err != nil {
			return err
		}
	}
	return nil
}

// rebuildArtifacts replays the artifact ops into empty tables.
func (st *Store) rebuildArtifacts(ctx context.Context) error {
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	err = func() error {
		for _, q := range []string{`DELETE FROM artifact_blobs`, `DELETE FROM artifact_comments`, `DELETE FROM artifact_versions`, `DELETE FROM artifacts`} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		ops, err := opsOf(ctx, tx, `SELECT `+opColumns+` FROM task_ops WHERE scope LIKE 'artifact:%' ORDER BY hlc, peer_id, seq`)
		if err != nil {
			return err
		}
		for _, o := range ops {
			var b ArtifactBody
			if err := json.Unmarshal([]byte(o.Body), &b); err != nil {
				return fmt.Errorf("task: op %s: %w", o.ID, err)
			}
			if err := applyArtifact(ctx, tx, o, &b); err != nil {
				return err
			}
		}
		return nil
	}()
	if err != nil {
		return errors.Join(err, tx.Rollback())
	}
	return tx.Commit()
}

// onChain narrows a read of the rows of artifact_versions or artifact_comments (alias) to the
// rows whose op is on the network chain, as WatchArtifacts sends them: for a caller who may not
// see private artifacts. The rows an artifact got while it was private stay out of sight when
// it is shared again, since they never reached the chain. on_chain is set when the row is
// written (applyArtifact), so the filter is a column.
func onChain(alias string, private bool) string {
	if private {
		return ""
	}
	return ` AND ` + alias + `.on_chain`
}

// titleColumn is the title to answer: the stored one, or for a caller who may not see private
// artifacts the title a peer holds (net_title, set by the ops on the network chain only), since
// a title set while the artifact was private never left the node.
func titleColumn(private bool) string {
	if private {
		return "a.title"
	}
	return "COALESCE(a.net_title, a.title)"
}

func artifactColumns(private bool) string {
	return `a.id, a.project, a.kind, ` + titleColumn(private) + `, a.private, a.deleted, a.created_at, a.created_by,
	(SELECT count(*) FROM artifact_versions v WHERE v.artifact_id = a.id` + onChain("v", private) + `),
	(SELECT count(*) FROM artifact_comments c WHERE c.artifact_id = a.id` + onChain("c", private) + `)`
}

func scanArtifact(sc scanner) (*Artifact, error) {
	var a Artifact
	err := sc.Scan(&a.ID, &a.Project, &a.Kind, &a.Title, &a.Private, &a.Removed, &a.CreatedAt, &a.CreatedBy, &a.Versions, &a.Comments)
	return &a, err
}

func queryArtifact(ctx context.Context, q rowQuerier, id string, private bool) (*Artifact, error) {
	return scanArtifact(q.QueryRowContext(ctx, `SELECT `+artifactColumns(private)+` FROM artifacts a WHERE a.id = ?`, id))
}

// The reads below take private: the caller's right to see private artifacts, decided by the
// caller of the method (the role view, the same rule as WatchArtifacts). Without it a private
// artifact is not found, as an unknown id is.

// readable is the artifact when it exists and the caller may see it.
func (st *Store) readable(ctx context.Context, id string, private bool) (*Artifact, error) {
	a, err := queryArtifact(ctx, st.db.DB, id, private)
	if errors.Is(err, sql.ErrNoRows) || err == nil && a.Private && !private {
		return nil, notFoundArtifact(id)
	}
	return a, err
}

// GetArtifact is an artifact with its heads; a removed one is still returned, marked.
func (st *Store) GetArtifact(ctx context.Context, id string, private bool) (*Artifact, error) {
	a, err := st.readable(ctx, id, private)
	if err != nil {
		return nil, err
	}
	heads, err := st.ArtifactHeads(ctx, private, id)
	a.Heads = heads[id]
	return a, err
}

// ArtifactHeads is the heads of each artifact in ids, in one query: the versions no other
// version names as a parent, oldest first. An artifact with no version has no entry.
func (st *Store) ArtifactHeads(ctx context.Context, private bool, ids ...string) (map[string][]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := st.db.QueryContext(ctx, `SELECT v.artifact_id, v.id FROM artifact_versions v WHERE v.artifact_id IN (?`+strings.Repeat(", ?", len(ids)-1)+`)
		`+onChain("v", private)+` AND NOT EXISTS (SELECT 1 FROM artifact_versions c WHERE c.artifact_id = v.artifact_id AND list_contains(c.parents, v.id)`+onChain("c", private)+`) ORDER BY v.hlc, v.id`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make(map[string][]string, len(ids))
	for rows.Next() {
		var art, v string
		if err := rows.Scan(&art, &v); err != nil {
			return nil, err
		}
		out[art] = append(out[art], v)
	}
	return out, rows.Err()
}

// ListArtifacts lists a project's artifacts, oldest first; project "" lists every project's.
// Removed ones are left out unless removed is set.
func (st *Store) ListArtifacts(ctx context.Context, project string, removed, private bool) ([]*Artifact, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT `+artifactColumns(private)+` FROM artifacts a
		WHERE (? = '' OR a.project = ?) AND (? OR NOT a.deleted) AND (? OR NOT a.private) ORDER BY a.created_at, a.id`, project, project, removed, private)
	if err != nil {
		return nil, err
	}
	var out []*Artifact
	for rows.Next() {
		a, err := scanArtifact(rows)
		if err != nil {
			return nil, errors.Join(err, rows.Close())
		}
		out = append(out, a)
	}
	return out, errors.Join(rows.Err(), rows.Close())
}

// ListArtifactVersions lists an artifact's versions, newest first.
func (st *Store) ListArtifactVersions(ctx context.Context, id string, private bool) ([]*ArtifactVersion, error) {
	if _, err := st.readable(ctx, id, private); err != nil {
		return nil, err
	}
	rows, err := st.db.QueryContext(ctx, `SELECT id, artifact_id, n, author, parents, body_kind, CAST(body AS VARCHAR), note, hlc
		FROM artifact_versions v WHERE v.artifact_id = ?`+onChain("v", private)+` ORDER BY v.hlc DESC, v.id`, id)
	if err != nil {
		return nil, err
	}
	var out []*ArtifactVersion
	for rows.Next() {
		var v ArtifactVersion
		var parents strList
		var body string
		if err := rows.Scan(&v.ID, &v.ArtifactID, &v.N, &v.Author, &parents, &v.BodyKind, &body, &v.Note, &v.HLC); err != nil {
			return nil, errors.Join(err, rows.Close())
		}
		v.Parents, v.Body = parents, json.RawMessage(body)
		out = append(out, &v)
	}
	return out, errors.Join(rows.Err(), rows.Close())
}

// ListArtifactComments lists an artifact's comments, newest first.
func (st *Store) ListArtifactComments(ctx context.Context, id string, private bool) ([]*ArtifactComment, error) {
	if _, err := st.readable(ctx, id, private); err != nil {
		return nil, err
	}
	rows, err := st.db.QueryContext(ctx, `SELECT id, artifact_id, version_id, element, text, reply_to, via, device_id, author, resolved, hlc
		FROM artifact_comments c WHERE c.artifact_id = ?`+onChain("c", private)+` ORDER BY c.hlc DESC, c.id`, id)
	if err != nil {
		return nil, err
	}
	var out []*ArtifactComment
	for rows.Next() {
		var c ArtifactComment
		if err := rows.Scan(&c.ID, &c.ArtifactID, &c.VersionID, &c.Element, &c.Text, &c.ReplyTo, &c.Via, &c.DeviceID, &c.Author, &c.Resolved, &c.HLC); err != nil {
			return nil, errors.Join(err, rows.Close())
		}
		out = append(out, &c)
	}
	return out, errors.Join(rows.Err(), rows.Close())
}

// ListArtifactOps lists every op of an artifact's scope in log order (approve, role, cosign
// and migrate_floor ops are only here: ahto does not fold them). A caller who may not see
// private artifacts gets the ops on the network chain, as WatchArtifacts sends them: the ones
// from before an artifact was made private stay, and an artifact with none is not found.
func (st *Store) ListArtifactOps(ctx context.Context, id string, private bool) ([]*ArtifactOp, error) {
	a, err := queryArtifact(ctx, st.db.DB, id, true)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFoundArtifact(id)
	}
	if err != nil {
		return nil, err
	}
	ops, err := st.ops(ctx, `SELECT `+opColumns+` FROM task_ops WHERE scope = ? AND (? OR network <> '') ORDER BY hlc, peer_id, seq`, scopeArtifact+id, private)
	if err == nil && len(ops) == 0 && a.Private && !private {
		return nil, notFoundArtifact(id)
	}
	out := make([]*ArtifactOp, len(ops))
	for i, o := range ops {
		out[i] = o.artifactOp()
	}
	return out, err
}

// Bounds of a WatchArtifacts stream (RFC 0066 phase 3): a cursor that would replay more ops
// than watchReplayMax is too old to resume (the client lists again), and a client more than
// watchLagMax ops behind is cut. The backlog stays in the log, not in memory, so a slow
// client costs the writers nothing.
const (
	watchReplayMax = 10000
	watchLagMax    = 4096
)

// WatchArtifacts sends each artifact op as it is applied, after the ops past after_hlc when
// it is set, through the same fan-out as WatchTasks. With project, only the ops of that
// project's artifacts; with artifact, only that artifact's; with kinds, only those kinds.
// An op on the node-local chain (a private artifact's) goes only when private is true: the
// caller's right to see private artifacts, decided by the caller of this method.
func (st *Store) WatchArtifacts(ctx context.Context, project, artifact, after string, kinds []string, private bool, send func(*ArtifactOp) error) error {
	f := follow{after: after, where: "kind LIKE 'artifact.%'", replayMax: st.watchReplay, lagMax: st.watchLag}
	if !private {
		f.where += " AND network <> ''"
	}
	if artifact != "" {
		if _, err := queryArtifact(ctx, st.db, artifact, true); errors.Is(err, sql.ErrNoRows) {
			return notFoundArtifact(artifact)
		} else if err != nil {
			return err
		}
		f.where, f.args = f.where+" AND scope = ?", append(f.args, scopeArtifact+artifact)
	}
	if project != "" {
		if ok, err := st.exists(ctx, project); err != nil || !ok {
			return errors.Join(err, notFoundIf(!ok && err == nil, project))
		}
		f.where, f.args = f.where+" AND task_id IN (SELECT id FROM artifacts WHERE project = ?)", append(f.args, project)
	}
	if len(kinds) > 0 {
		in := make([]string, len(kinds))
		for i, k := range kinds {
			in[i] = "?"
			f.args = append(f.args, k)
		}
		f.where += " AND kind IN (" + strings.Join(in, ", ") + ")"
	}
	return st.follow(ctx, f, func(o *op) error { return send(o.artifactOp()) })
}

// rowQuerier reads one row: the database or a write's transaction.
type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

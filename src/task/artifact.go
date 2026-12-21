package task

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/picture"
)

// Artifacts are more kinds of the one op log (atlas/rfc/0066-artifacts-on-the-signed-log.md,
// phase 2). This file is the shape of an artifact op's body and every rule the body must
// meet before an op is written: the refusals carry a stable code as the start of their
// message ("too_large: ..."), so a client matches on it.

// Op kinds of the artifact scope that phase 2 writes, and the ones it names but refuses.
const (
	kindCreate     = "artifact.create"
	kindVersion    = "artifact.version"
	kindComment    = "artifact.comment"
	kindResolve    = "artifact.resolve"
	kindRetitle    = "artifact.retitle"
	kindPrivate    = "artifact.private"
	kindRemove     = "artifact.remove"
	kindApprove    = "artifact.approve"
	kindRole       = "artifact.role"
	kindCosign     = "artifact.cosign"
	kindMigrateFlr = "artifact.migrate_floor"
	kindState      = "artifact.state" // phase 8
	kindEffect     = "artifact.effect"
	kindLease      = "artifact.lease"
)

// Refusal codes. The first group are limits (RESOURCE_EXHAUSTED), the rest bad input.
const (
	CodeTooLarge        = "too_large"
	CodeTooManyBlobs    = "too_many_blobs"
	CodeProjectFull     = "project_full"
	CodeTooManyVersions = "too_many_versions"
	CodeTooManyComments = "too_many_comments"
	CodeTooManyArtifact = "too_many_artifacts"
	CodeBadMediaType    = "bad_media_type"
	CodeBadPicture      = "bad_picture"
	CodeBadCode         = "bad_code"
	CodeBadSite         = "bad_site"
	CodeBadBody         = "bad_body"
	CodeBadVersion      = "bad_version"
	CodeBadElement      = "bad_element"
	CodeUnknownKind     = "unknown_op_kind"
	CodeReservedKind    = "reserved_kind"
	CodeNotBuilt        = "not_built"
)

var limitCodes = []string{CodeTooLarge, CodeTooManyBlobs, CodeProjectFull, CodeTooManyVersions, CodeTooManyComments, CodeTooManyArtifact}

// refuse is a refusal with its code first.
func refuse(code, format string, a ...any) error {
	c := codes.InvalidArgument
	if slices.Contains(limitCodes, code) {
		c = codes.ResourceExhausted
	}
	return status.Error(c, code+": "+fmt.Sprintf(format, a...))
}

// ArtifactLimits are the bounds of RFC 0066's table. A zero field is its default.
type ArtifactLimits struct {
	Body      int   // op body bytes
	Blob      int64 // bytes of one blob
	Project   int64 // blob bytes per project
	Blobs     int   // blobs per artifact
	Versions  int
	Comments  int
	Artifacts int // per project
}

// DefaultArtifactLimits are RFC 0066's (32 MiB and 1 GiB by the owner, 2026-12-20).
func DefaultArtifactLimits() ArtifactLimits {
	return ArtifactLimits{Body: 64 << 10, Blob: 32 << 20, Project: 1 << 30, Blobs: 200, Versions: 1000, Comments: 5000, Artifacts: 500}
}

func (l ArtifactLimits) withDefaults() ArtifactLimits {
	d := DefaultArtifactLimits()
	l.Body, l.Blob, l.Project = cmpOr(l.Body, d.Body), cmpOr(l.Blob, d.Blob), cmpOr(l.Project, d.Project)
	l.Blobs, l.Versions = cmpOr(l.Blobs, d.Blobs), cmpOr(l.Versions, d.Versions)
	l.Comments, l.Artifacts = cmpOr(l.Comments, d.Comments), cmpOr(l.Artifacts, d.Artifacts)
	return l
}

func cmpOr[T int | int64](v, d T) T {
	if v == 0 {
		return d
	}
	return v
}

// ArtifactBody is the JSON body of an artifact op; each kind uses its own fields.
type ArtifactBody struct {
	// create
	Project string `json:"project,omitempty"`
	Title   string `json:"title,omitempty"` // create, retitle
	Kind    string `json:"kind,omitempty"`  // create: picture, image or code
	// create (when true) and private: nil is absent
	Private *bool `json:"private,omitempty"`

	// version
	N       int64           `json:"n,omitempty"`
	Parents []string        `json:"parents,omitempty"`
	Picture json.RawMessage `json:"picture,omitempty"`
	Blob    *BlobRef        `json:"blob,omitempty"`
	Code    *CodeBody       `json:"code,omitempty"`
	Site    *SiteBody       `json:"site,omitempty"`
	Note    string          `json:"note,omitempty"`

	// comment, approve, cosign: the version id
	Version  string           `json:"version,omitempty"`
	Element  *ArtifactElement `json:"element,omitempty"`
	Text     string           `json:"text,omitempty"`
	ReplyTo  string           `json:"reply_to,omitempty"`
	Via      string           `json:"via,omitempty"`
	DeviceID string           `json:"device_id,omitempty"`

	// resolve
	Comment  string `json:"comment,omitempty"`
	Resolved *bool  `json:"resolved,omitempty"`

	// approve (ahto checks schema and bounds, never reads a verdict)
	Verdict string  `json:"verdict,omitempty"`
	Shadow  *Shadow `json:"shadow,omitempty"`
	Budget  *int64  `json:"budget,omitempty"`

	// role
	Member string `json:"member,omitempty"`
	Role   string `json:"role,omitempty"`

	// migrate_floor
	Contract       *uint32 `json:"contract,omitempty"`
	OverrideReason string  `json:"override_reason,omitempty"`
}

// ArtifactElement is a node or an edge of a picture; an edge's id is "<from>-><to>".
type ArtifactElement struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// BlobRef names a blob: the signature of the op covers the hash and the size.
type BlobRef struct {
	SHA256    string `json:"sha256"`
	Bytes     int64  `json:"bytes"`
	MediaType string `json:"media_type"`
}

// CodeBody is a code version: a module as a blob or a script inline.
type CodeBody struct {
	Lang     string   `json:"lang"`
	Source   string   `json:"source,omitempty"`
	Blob     *BlobRef `json:"blob,omitempty"`
	Contract uint32   `json:"contract"`
	Asks     []string `json:"asks,omitempty"`
	ViewKind string   `json:"view_kind"`
}

// SiteBody is a site version: its files are all blobs.
type SiteBody struct {
	Entry string     `json:"entry"`
	Files []SiteFile `json:"files"`
}

// SiteFile is one file of a site.
type SiteFile struct {
	Path string  `json:"path"`
	Blob BlobRef `json:"blob"`
}

// Shadow is the shadow replay summary of an approval, kept as Term wrote it.
type Shadow struct {
	Events  uint32 `json:"events"`
	Digest  string `json:"digest"`
	Changed bool   `json:"changed"`
}

var (
	bodyKinds   = []string{"picture", "image", "code"}
	rasterTypes = []string{"image/png", "image/jpeg", "image/webp", "image/gif"}
	blobTypes   = append(slices.Clone(rasterTypes), "video/mp4", "application/json", "application/wasm", "text/javascript", "text/html", "text/css")
	siteTypes   = append(slices.Clone(rasterTypes), "text/html", "text/css", "text/javascript")
	viewKinds   = []string{"document", "table", "chart", "controls", "layout", "canvas", "site"}
	langTypes   = map[string]string{"wasm": "application/wasm", "js": "text/javascript"}
	verdicts    = []string{"run", "canary", "refuse"}
	memberRoles = []string{"owner", "editor", "runner", "viewer", "none"}
	sha256Hex   = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Bounds RFC 0066 fixes in the kind table.
const (
	maxTitle     = 200
	maxComment   = 1024
	maxID        = 128
	maxAsks      = 16
	maxAskBytes  = 64
	maxSiteFiles = 64
	maxPath      = 256
	maxReason    = 512
)

// writableKind says whether kind is one phase 2 writes; any other is refused with its code.
func writableKind(kind string) error {
	switch {
	case kind == kindEffect || kind == kindLease:
		return refuse(CodeReservedKind, "%s is reserved for a later phase of Term's design", kind)
	case kind == kindState:
		return refuse(CodeNotBuilt, "%s is built in phase 8 of RFC 0066", kind)
	case !slices.Contains(artifactKinds, kind):
		return refuse(CodeUnknownKind, "%q is not an artifact op kind", kind)
	}
	return nil
}

// validate checks a body for its kind: schema and bounds only, never state (the store checks
// that the parents and the artifact exist).
func (b *ArtifactBody) validate(kind string, lim ArtifactLimits) error {
	switch kind {
	case kindCreate:
		if err := checkText("project", b.Project, maxID); err != nil {
			return err
		}
		if !slices.Contains(bodyKinds, b.Kind) {
			return refuse(CodeBadBody, "kind %q is not picture, image or code", b.Kind)
		}
		return checkText("title", b.Title, maxTitle)
	case kindRetitle:
		return checkText("title", b.Title, maxTitle)
	case kindPrivate:
		if b.Private == nil {
			return refuse(CodeBadBody, "private is needed")
		}
	case kindRemove:
	case kindVersion:
		return b.validateVersion(lim)
	case kindComment:
		return b.validateComment()
	case kindResolve:
		if b.Resolved == nil {
			return refuse(CodeBadBody, "resolved is needed")
		}
		return checkText("comment", b.Comment, maxID)
	case kindApprove:
		if !slices.Contains(verdicts, b.Verdict) || b.Shadow == nil || !sha256Hex.MatchString(b.Shadow.Digest) || b.Budget != nil && *b.Budget < 0 {
			return refuse(CodeBadBody, "approve needs a verdict (run, canary or refuse), a shadow with a sha256 digest and a budget of at least 0")
		}
		return checkText("version", b.Version, maxID)
	case kindCosign:
		return checkText("version", b.Version, maxID)
	case kindRole:
		if !slices.Contains(memberRoles, b.Role) {
			return refuse(CodeBadBody, "role %q is not owner, editor, runner, viewer or none", b.Role)
		}
		return checkText("member", b.Member, maxID)
	case kindMigrateFlr:
		if b.Contract == nil || len(b.OverrideReason) > maxReason {
			return refuse(CodeBadBody, "migrate_floor needs a contract and a reason of at most %d bytes", maxReason)
		}
	}
	return nil
}

func checkText(field, s string, max int) error {
	switch {
	case strings.TrimSpace(s) == "":
		return refuse(CodeBadBody, "%s is empty", field)
	case len(s) > max:
		return refuse(CodeTooLarge, "%s is %d bytes, more than the %d allowed", field, len(s), max)
	case !utf8.ValidString(s):
		return refuse(CodeBadBody, "%s is not UTF-8", field)
	}
	return nil
}

func (b *ArtifactBody) validateComment() error {
	if err := checkText("version", b.Version, maxID); err != nil {
		return err
	}
	if err := checkText("text", b.Text, maxComment); err != nil {
		return err
	}
	if e := b.Element; e != nil {
		if e.Kind != "node" && e.Kind != "edge" || e.ID == "" || len(e.ID) > 2*maxID+2 {
			return refuse(CodeBadElement, "element needs kind node or edge and an id")
		}
	}
	switch {
	case len(b.ReplyTo) > maxID:
		return refuse(CodeTooLarge, "reply_to is longer than %d bytes", maxID)
	case b.Via != "" && b.Via != "phone", b.Via == "phone" && (b.DeviceID == "" || len(b.DeviceID) > maxID), b.Via == "" && b.DeviceID != "":
		return refuse(CodeBadBody, "via is empty or phone, and phone needs a device_id")
	}
	return nil
}

func (b *ArtifactBody) validateVersion(lim ArtifactLimits) error {
	n := 0
	for _, has := range []bool{len(b.Picture) > 0, b.Blob != nil, b.Code != nil, b.Site != nil} {
		if has {
			n++
		}
	}
	if n != 1 {
		return refuse(CodeBadBody, "a version has exactly one of picture, blob, code or site")
	}
	if len(b.Parents) > 2 || len(b.Parents) == 2 && b.Parents[0] == b.Parents[1] {
		return refuse(CodeBadVersion, "a version has 0 to 2 different parents")
	}
	switch {
	case len(b.Picture) > 0:
		if err := picture.Check(b.Picture); err != nil {
			return refuse(CodeBadPicture, "%v", err)
		}
	case b.Blob != nil:
		return b.Blob.check(blobTypes, lim)
	case b.Code != nil:
		return b.Code.check(lim)
	default:
		return b.Site.check(lim)
	}
	return nil
}

func (r *BlobRef) check(allowed []string, lim ArtifactLimits) error {
	switch {
	case !sha256Hex.MatchString(r.SHA256):
		return refuse(CodeBadBody, "blob sha256 is not 64 lower-case hex digits")
	case !slices.Contains(allowed, r.MediaType):
		return refuse(CodeBadMediaType, "media_type %q is not allowed here", r.MediaType)
	case r.Bytes < 1:
		return refuse(CodeBadBody, "blob bytes is below 1")
	case r.Bytes > lim.Blob:
		return refuse(CodeTooLarge, "blob is %d bytes, more than the %d allowed", r.Bytes, lim.Blob)
	}
	return nil
}

func (c *CodeBody) check(lim ArtifactLimits) error {
	want, ok := langTypes[c.Lang]
	switch {
	case !ok:
		return refuse(CodeBadCode, "lang %q is not wasm or js", c.Lang)
	case !slices.Contains(viewKinds, c.ViewKind):
		return refuse(CodeBadCode, "view_kind %q is not one of %s", c.ViewKind, strings.Join(viewKinds, ", "))
	case len(c.Asks) > maxAsks:
		return refuse(CodeBadCode, "more than %d asks", maxAsks)
	case (c.Source != "") == (c.Blob != nil):
		return refuse(CodeBadCode, "a code version has exactly one of source or blob")
	}
	for _, a := range c.Asks {
		if a == "" || len(a) > maxAskBytes {
			return refuse(CodeBadCode, "an ask is 1 to %d bytes", maxAskBytes)
		}
	}
	if c.Blob != nil {
		return c.Blob.check([]string{want}, lim)
	}
	if len(c.Source) > lim.Body || !utf8.ValidString(c.Source) {
		return refuse(CodeTooLarge, "source is not UTF-8 or is longer than the %d allowed inline: use a blob", lim.Body)
	}
	return nil
}

func (s *SiteBody) check(lim ArtifactLimits) error {
	if len(s.Files) == 0 || len(s.Files) > maxSiteFiles {
		return refuse(CodeBadSite, "a site has 1 to %d files", maxSiteFiles)
	}
	seen := make(map[string]bool, len(s.Files))
	for i := range s.Files {
		f := &s.Files[i]
		if err := checkSitePath(f.Path); err != nil {
			return err
		}
		if seen[f.Path] {
			return refuse(CodeBadSite, "path %q is twice in the site", f.Path)
		}
		seen[f.Path] = true
		if err := f.Blob.check(siteTypes, lim); err != nil {
			return err
		}
	}
	if !seen[s.Entry] {
		return refuse(CodeBadSite, "entry %q is not one of the files", s.Entry)
	}
	return nil
}

// checkSitePath refuses anything but a relative path of clean parts.
func checkSitePath(p string) error {
	bad := p == "" || len(p) > maxPath || p[0] == '/' || strings.ContainsAny(p, "\x00\\") || !utf8.ValidString(p)
	for part := range strings.SplitSeq(p, "/") {
		bad = bad || part == "" || part == "." || part == ".."
	}
	if bad {
		return refuse(CodeBadSite, "path %q is not a clean relative path", p)
	}
	return nil
}

// blobs lists every blob the body names.
func (b *ArtifactBody) blobs() []BlobRef {
	switch {
	case b.Blob != nil:
		return []BlobRef{*b.Blob}
	case b.Code != nil && b.Code.Blob != nil:
		return []BlobRef{*b.Code.Blob}
	case b.Site != nil:
		out := make([]BlobRef, len(b.Site.Files))
		for i, f := range b.Site.Files {
			out[i] = f.Blob
		}
		return out
	}
	return nil
}

// marshal is the compact JSON of the body, refused past the op body limit.
func (b *ArtifactBody) marshal(lim ArtifactLimits) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(b); err != nil {
		return "", err
	}
	raw := bytes.TrimRight(buf.Bytes(), "\n")
	if len(raw) > lim.Body {
		return "", refuse(CodeTooLarge, "the op body is %d bytes, more than the %d allowed", len(raw), lim.Body)
	}
	return string(raw), nil
}

// checkArtifactOp is the check of a received or imported artifact op: the kind, the scope
// and a body that has no field the kind does not know.
func checkArtifactOp(o *op, lim ArtifactLimits) error {
	if err := checkScope(o); err != nil {
		return err
	}
	if err := writableKind(o.Kind); err != nil {
		return err
	}
	dec := json.NewDecoder(strings.NewReader(o.Body))
	dec.DisallowUnknownFields()
	var b ArtifactBody
	if err := dec.Decode(&b); err != nil {
		return refuse(CodeBadBody, "body: %v", err)
	}
	if len(o.Body) > lim.Body {
		return refuse(CodeTooLarge, "the op body is %d bytes, more than the %d allowed", len(o.Body), lim.Body)
	}
	return b.validate(o.Kind, lim)
}

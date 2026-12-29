package task

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	artifactv1 "github.com/inorbithr/ahto/sdk/go/ahto/artifact/v1"
	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
)

const testPicture = `{"kind":"diagram","title":"t","nodes":[{"id":"a","name":"A","x":0,"y":0,"w":10,"h":10},{"id":"b","name":"B","x":20,"y":0,"w":10,"h":10}],"edges":[{"from":"a","to":"b"}]}`

func sha(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func ptr[T any](v T) *T { return &v }

// artFix is a store with one project and helpers that fail the test on an unexpected refusal.
type artFix struct {
	t       testing.TB
	st      *Store
	project string
	path    string
}

func newArtFix(t testing.TB, o Options) *artFix {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tasks.duckdb")
	st, err := Open(t.Context(), Settings{Path: path}, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &artFix{t: t, st: st, project: add(t, st, "", "project").GetId(), path: path}
}

func (f *artFix) write(id, kind string, b *ArtifactBody) *ArtifactOp {
	f.t.Helper()
	o, err := f.st.WriteArtifactOp(f.t.Context(), id, kind, b)
	if err != nil {
		f.t.Fatalf("%s: %v", kind, err)
	}
	return o
}

func (f *artFix) create(kind string, private bool) string {
	f.t.Helper()
	b := &ArtifactBody{Project: f.project, Title: "T", Kind: kind}
	if private {
		b.Private = ptr(true)
	}
	return f.write("", kindCreate, b).ArtifactID
}

func (f *artFix) version(id string, b *ArtifactBody) string {
	f.t.Helper()
	return f.write(id, kindVersion, b).ID
}

// refusedWith checks err is a refusal whose message starts with code.
func refusedWith(t testing.TB, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("want %s, got no error", code)
	}
	if msg := status.Convert(err).Message(); !strings.HasPrefix(msg, code+":") {
		t.Fatalf("want %s, got %v", code, err)
	}
}

// Every op kind round-trips: written, applied to the view, and listed from the log.
func TestArtifactOpKindsRoundTrip(t *testing.T) {
	t.Parallel()
	f := newArtFix(t, Options{})
	id := f.create("picture", false)
	v1 := f.version(id, &ArtifactBody{Picture: json.RawMessage(testPicture), Note: "first"})
	v2 := f.version(id, &ArtifactBody{Picture: json.RawMessage(testPicture), Parents: []string{v1}})
	c := f.write(id, kindComment, &ArtifactBody{Version: v1, Text: "looks right", Element: &ArtifactElement{Kind: "node", ID: "a"}}).ID
	f.write(id, kindComment, &ArtifactBody{Version: v2, Text: "edge", ReplyTo: c, Element: &ArtifactElement{Kind: "edge", ID: "a->b"}, Via: "phone", DeviceID: "dev1"})
	f.write(id, kindResolve, &ArtifactBody{Comment: c, Resolved: ptr(true)})
	f.write(id, kindRetitle, &ArtifactBody{Title: "Renamed"})
	f.write(id, kindApprove, &ArtifactBody{Version: v2, Verdict: "run", Shadow: &Shadow{Events: 3, Digest: sha("x")}, Budget: ptr(int64(5))})
	f.write(id, kindRole, &ArtifactBody{Member: "peer-b", Role: "editor"})
	f.write(id, kindCosign, &ArtifactBody{Version: v2})
	f.write(id, kindMigrateFlr, &ArtifactBody{Contract: ptr(uint32(2)), OverrideReason: "because"})

	a, err := f.st.GetArtifact(t.Context(), id, true)
	if err != nil {
		t.Fatal(err)
	}
	if a.Title != "Renamed" || a.Versions != 2 || a.Comments != 2 || a.Private || a.Removed || len(a.Heads) != 1 || a.Heads[0] != v2 {
		t.Fatalf("artifact = %+v", a)
	}
	cs, _ := f.st.ListArtifactComments(t.Context(), id, true)
	resolved := map[string]bool{}
	for _, c := range cs {
		resolved[c.ID] = c.Resolved
	}
	if len(cs) != 2 || !resolved[c] {
		t.Fatalf("comments = %+v", cs)
	}
	vs, _ := f.st.ListArtifactVersions(t.Context(), id, true)
	if len(vs) != 2 || vs[0].N != 2 || vs[1].N != 1 || vs[1].Note != "first" || vs[0].Parents[0] != v1 {
		t.Fatalf("versions = %+v", vs)
	}
	ops, _ := f.st.ListArtifactOps(t.Context(), id, true)
	if len(ops) != 11 {
		t.Fatalf("%d ops in the log, want 11", len(ops))
	}

	f.write(id, kindRemove, nil)
	if _, err := f.st.WriteArtifactOp(t.Context(), id, kindRetitle, &ArtifactBody{Title: "x"}); status.Code(err) != codes.NotFound {
		t.Fatalf("a write to a removed artifact = %v, want NotFound", err)
	}
	if a, _ = f.st.GetArtifact(t.Context(), id, true); !a.Removed || a.Versions != 2 {
		t.Fatalf("removed artifact = %+v: the tombstone keeps versions and comments", a)
	}
	if l, _ := f.st.ListArtifacts(t.Context(), f.project, false, true); len(l) != 0 {
		t.Fatalf("a removed artifact is listed: %+v", l)
	}
	if l, _ := f.st.ListArtifacts(t.Context(), f.project, true, true); len(l) != 1 {
		t.Fatalf("removed = true lists %d, want 1", len(l))
	}
}

// Code, site and blob bodies are stored; two writers make two heads.
func TestArtifactBodiesAndHeads(t *testing.T) {
	t.Parallel()
	f := newArtFix(t, Options{})
	code := f.create("code", false)
	f.version(code, &ArtifactBody{Code: &CodeBody{Lang: "js", Source: "function init(){}", ViewKind: "document", Contract: 1, Asks: []string{"read"}}})
	f.version(code, &ArtifactBody{Code: &CodeBody{Lang: "wasm", Blob: &BlobRef{SHA256: sha("m"), Bytes: 10, MediaType: "application/wasm"}, ViewKind: "site"}})
	f.version(code, &ArtifactBody{Site: &SiteBody{Entry: "index.html", Files: []SiteFile{
		{Path: "index.html", Blob: BlobRef{SHA256: sha("h"), Bytes: 5, MediaType: "text/html"}},
		{Path: "a/b.png", Blob: BlobRef{SHA256: sha("p"), Bytes: 7, MediaType: "image/png"}}}}})
	img := f.create("image", false)
	f.version(img, &ArtifactBody{Blob: &BlobRef{SHA256: sha("i"), Bytes: 9, MediaType: "image/png"}})

	pic := f.create("picture", false)
	root := f.version(pic, &ArtifactBody{Picture: json.RawMessage(testPicture)})
	f.version(pic, &ArtifactBody{Picture: json.RawMessage(testPicture), Parents: []string{root}})
	f.version(pic, &ArtifactBody{Picture: json.RawMessage(testPicture), Parents: []string{root}})
	a, _ := f.st.GetArtifact(t.Context(), pic, true)
	if len(a.Heads) != 2 {
		t.Fatalf("heads = %v, want two", a.Heads)
	}
}

// Every refusal has its stable code, and nothing is written for it.
func TestArtifactRefusals(t *testing.T) {
	t.Parallel()
	lim := ArtifactLimits{Versions: 2, Comments: 1, Artifacts: 3, Blobs: 1, Project: 100, Blob: 50}
	f := newArtFix(t, Options{Artifacts: lim})
	pic := f.create("picture", false)
	v := f.version(pic, &ArtifactBody{Picture: json.RawMessage(testPicture)})
	code := f.create("code", false)
	f.create("image", false)
	png := BlobRef{SHA256: sha("p"), Bytes: 10, MediaType: "image/png"}
	site := func(path string, entry string) *ArtifactBody {
		return &ArtifactBody{Site: &SiteBody{Entry: entry, Files: []SiteFile{{Path: path, Blob: png}}}}
	}
	long := strings.Repeat("x", 201)
	for name, tc := range map[string]struct {
		id, kind string
		b        *ArtifactBody
		code     string
	}{
		"unknown kind":               {pic, "artifact.x-foo", &ArtifactBody{}, CodeUnknownKind},
		"effect reserved":            {pic, kindEffect, &ArtifactBody{}, CodeReservedKind},
		"lease reserved":             {pic, kindLease, &ArtifactBody{}, CodeReservedKind},
		"state not built":            {pic, kindState, &ArtifactBody{}, CodeNotBuilt},
		"title too long":             {pic, kindRetitle, &ArtifactBody{Title: long}, CodeTooLarge},
		"bad picture":                {pic, kindVersion, &ArtifactBody{Picture: json.RawMessage(`{"kind":"nope"}`)}, CodeBadPicture},
		"two bodies":                 {pic, kindVersion, &ArtifactBody{Picture: json.RawMessage(testPicture), Blob: &png}, CodeBadBody},
		"blob in a picture":          {pic, kindVersion, &ArtifactBody{Blob: &png}, CodeBadBody},
		"svg":                        {code, kindVersion, &ArtifactBody{Blob: &BlobRef{SHA256: sha("s"), Bytes: 1, MediaType: "image/svg+xml"}}, CodeBadMediaType},
		"blob too big":               {code, kindVersion, &ArtifactBody{Code: &CodeBody{Lang: "wasm", ViewKind: "site", Blob: &BlobRef{SHA256: sha("s"), Bytes: 51, MediaType: "application/wasm"}}}, CodeTooLarge},
		"bad lang":                   {code, kindVersion, &ArtifactBody{Code: &CodeBody{Lang: "py", Source: "x", ViewKind: "site"}}, CodeBadCode},
		"source and blob":            {code, kindVersion, &ArtifactBody{Code: &CodeBody{Lang: "js", Source: "x", ViewKind: "site", Blob: &BlobRef{SHA256: sha("s"), Bytes: 1, MediaType: "text/javascript"}}}, CodeBadCode},
		"neither":                    {code, kindVersion, &ArtifactBody{Code: &CodeBody{Lang: "js", ViewKind: "site"}}, CodeBadCode},
		"17 asks":                    {code, kindVersion, &ArtifactBody{Code: &CodeBody{Lang: "js", Source: "x", ViewKind: "site", Asks: make([]string, 17)}}, CodeBadCode},
		"wasm as js":                 {code, kindVersion, &ArtifactBody{Code: &CodeBody{Lang: "js", ViewKind: "site", Blob: &BlobRef{SHA256: sha("s"), Bytes: 1, MediaType: "application/wasm"}}}, CodeBadMediaType},
		"source too large":           {code, kindVersion, &ArtifactBody{Code: &CodeBody{Lang: "js", ViewKind: "site", Source: strings.Repeat("x", 64<<10+1)}}, CodeTooLarge},
		"site dotdot":                {code, kindVersion, site("a/../b", "a/../b"), CodeBadSite},
		"site slash":                 {code, kindVersion, site("/a", "/a"), CodeBadSite},
		"site backslash":             {code, kindVersion, site(`a\b`, `a\b`), CodeBadSite},
		"site entry":                 {code, kindVersion, site("a.html", "b.html"), CodeBadSite},
		"comment on missing version": {pic, kindComment, &ArtifactBody{Version: "nope", Text: "x"}, CodeBadVersion},
		"comment missing element":    {pic, kindComment, &ArtifactBody{Version: v, Text: "x", Element: &ArtifactElement{Kind: "node", ID: "zz"}}, CodeBadElement},
		"comment missing edge":       {pic, kindComment, &ArtifactBody{Version: v, Text: "x", Element: &ArtifactElement{Kind: "edge", ID: "b->a"}}, CodeBadElement},
		"comment too long":           {pic, kindComment, &ArtifactBody{Version: v, Text: strings.Repeat("x", 1025)}, CodeTooLarge},
		"phone without device":       {pic, kindComment, &ArtifactBody{Version: v, Text: "x", Via: "phone"}, CodeBadBody},
		"resolve missing comment":    {pic, kindResolve, &ArtifactBody{Comment: "nope", Resolved: ptr(true)}, CodeBadBody},
		"bad parent":                 {pic, kindVersion, &ArtifactBody{Picture: json.RawMessage(testPicture), Parents: []string{"nope"}}, CodeBadVersion},
		"three parents":              {pic, kindVersion, &ArtifactBody{Picture: json.RawMessage(testPicture), Parents: []string{"a", "b", "c"}}, CodeBadVersion},
		"approve bad verdict":        {pic, kindApprove, &ArtifactBody{Version: v, Verdict: "maybe", Shadow: &Shadow{Digest: sha("x")}}, CodeBadBody},
		"role out of list":           {pic, kindRole, &ArtifactBody{Member: "m", Role: "boss"}, CodeBadBody},
		"cosign missing version":     {pic, kindCosign, &ArtifactBody{Version: "nope"}, CodeBadVersion},
		"migrate floor reason":       {pic, kindMigrateFlr, &ArtifactBody{Contract: ptr(uint32(1)), OverrideReason: strings.Repeat("x", 513)}, CodeBadBody},
		"too many artifacts":         {"", kindCreate, &ArtifactBody{Project: f.project, Title: "T", Kind: "picture"}, CodeTooManyArtifact},
		"not a project":              {"", kindCreate, &ArtifactBody{Project: "nope", Title: "T", Kind: "picture"}, ""},
	} {
		before := f.opCount()
		_, err := f.st.WriteArtifactOp(t.Context(), tc.id, tc.kind, tc.b)
		if tc.code == "" {
			if status.Code(err) != codes.InvalidArgument {
				t.Errorf("%s: err = %v", name, err)
			}
		} else if err == nil || !strings.HasPrefix(status.Convert(err).Message(), tc.code+":") {
			t.Errorf("%s: err = %v, want %s", name, err, tc.code)
		}
		if f.opCount() != before {
			t.Errorf("%s: the refused write left an op behind", name)
		}
	}
}

func (f *artFix) opCount() (n int) {
	f.t.Helper()
	if err := f.st.db.QueryRowContext(f.t.Context(), `SELECT count(*) FROM task_ops`).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// The count caps refuse the write past them; blobs are counted once per project.
func TestArtifactCountLimits(t *testing.T) {
	t.Parallel()
	f := newArtFix(t, Options{Artifacts: ArtifactLimits{Versions: 2, Comments: 1, Blobs: 2, Project: 100, Blob: 60}})
	pic := f.create("picture", false)
	v := f.version(pic, &ArtifactBody{Picture: json.RawMessage(testPicture)})
	f.version(pic, &ArtifactBody{Picture: json.RawMessage(testPicture)})
	_, err := f.st.WriteArtifactOp(t.Context(), pic, kindVersion, &ArtifactBody{Picture: json.RawMessage(testPicture)})
	refusedWith(t, err, CodeTooManyVersions)
	f.write(pic, kindComment, &ArtifactBody{Version: v, Text: "one"})
	_, err = f.st.WriteArtifactOp(t.Context(), pic, kindComment, &ArtifactBody{Version: v, Text: "two"})
	refusedWith(t, err, CodeTooManyComments)

	blob := func(name string, n int64) *ArtifactBody {
		return &ArtifactBody{Blob: &BlobRef{SHA256: sha(name), Bytes: n, MediaType: "image/png"}}
	}
	img, other, third := f.create("image", false), f.create("image", false), f.create("image", false)
	f.version(img, blob("a", 50))
	f.version(other, blob("a", 50)) // the same blob in the project counts its bytes once
	_, err = f.st.WriteArtifactOp(t.Context(), third, kindVersion, blob("b", 51))
	refusedWith(t, err, CodeProjectFull)
	f.version(third, blob("b", 50))
	f.version(img, blob("b", 50)) // already in the project: no more bytes

	code := f.create("code", false)
	file := func(p, name string) SiteFile {
		return SiteFile{Path: p, Blob: BlobRef{SHA256: sha(name), Bytes: 1, MediaType: "text/css"}}
	}
	_, err = f.st.WriteArtifactOp(t.Context(), code, kindVersion, &ArtifactBody{Site: &SiteBody{Entry: "a", Files: []SiteFile{file("a", "x"), file("b", "y"), file("c", "z")}}})
	refusedWith(t, err, CodeTooManyBlobs)
}

// A private artifact's ops never enter the network chain; the network chain has no gap.
func TestArtifactPrivateChain(t *testing.T) {
	t.Parallel()
	f := newArtFix(t, Options{Network: "net"})
	shared := f.create("picture", false)
	priv := f.create("picture", true)
	f.write(priv, kindRetitle, &ArtifactBody{Title: "secret"})
	f.write(shared, kindRetitle, &ArtifactBody{Title: "open"})
	f.write(shared, kindPrivate, &ArtifactBody{Private: ptr(true)}) // the last shared op
	f.write(shared, kindRetitle, &ArtifactBody{Title: "now private"})
	f.write(shared, kindPrivate, &ArtifactBody{Private: ptr(false)}) // written while private: local
	f.write(shared, kindRetitle, &ArtifactBody{Title: "shared again"})

	ops, err := f.st.ops(t.Context(), `SELECT `+opColumns+` FROM task_ops WHERE scope <> '' ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	var netHead, localHead string
	wantLocal := map[string]bool{"secret": true, "now private": true}
	nLocal := 0
	for _, o := range ops {
		if o.hash() != o.ID {
			t.Fatalf("op %s does not verify", o.ID)
		}
		var b ArtifactBody
		_ = json.Unmarshal([]byte(o.Body), &b)
		local := o.Network == ""
		if o.Scope == scopeArtifact+priv && !local {
			t.Errorf("an op of the private artifact is on the network chain: %s", o.Body)
		}
		if !local && o.Network != "net" {
			t.Errorf("network = %q", o.Network)
		}
		if local {
			nLocal++
			if o.PrevHash != localHead {
				t.Errorf("local op %s prev_hash %q, want %q", o.ID, o.PrevHash, localHead)
			}
			localHead = o.ID
			if o.Kind == kindRetitle && !wantLocal[b.Title] {
				t.Errorf("title %q went to the local chain", b.Title)
			}
		} else {
			if o.PrevHash != netHead {
				t.Errorf("network op %s prev_hash %q, want %q: the chain has a gap", o.ID, o.PrevHash, netHead)
			}
			netHead = o.ID
			if o.Kind == kindRetitle && wantLocal[b.Title] {
				t.Errorf("private title %q went to the network chain", b.Title)
			}
		}
	}
	// create(shared), retitle open, private:true, then the rest local until the chain resumes.
	if nLocal != 4 {
		t.Errorf("%d local ops, want 4 (create and retitle of the private artifact, the retitle while private, private:false)", nLocal)
	}
	a, _ := f.st.GetArtifact(t.Context(), shared, true)
	if a.Private || a.Title != "shared again" {
		t.Errorf("shared = %+v", a)
	}
	// The heads survive a reopen: the next op chains to the last one.
	_ = f.st.Close()
	st, err := Open(t.Context(), Settings{Path: f.path}, Options{Network: "net", PeerID: f.st.peer})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if st.heads[0] != netHead || st.heads[1] != localHead {
		t.Errorf("heads after reopen = %v, want %s and %s", st.heads, netHead, localHead)
	}
}

// Task ops stay v1 beside artifact ops: no scope, no network, the formula of before.
func TestTaskOpsUnchangedBesideArtifacts(t *testing.T) {
	t.Parallel()
	f := newArtFix(t, Options{})
	id := f.create("picture", false)
	f.write(id, kindRetitle, &ArtifactBody{Title: "x"})
	add(t, f.st, f.project, "child")
	ops, err := f.st.ops(t.Context(), `SELECT `+opColumns+` FROM task_ops WHERE scope = ''`)
	if err != nil || len(ops) < 2 {
		t.Fatalf("v1 ops = %d, %v", len(ops), err)
	}
	for _, o := range ops {
		sum := sha256.Sum256(fmt.Appendf(nil, "%s\n%d\n%s\n%s\n%s\n%s", o.Peer, o.Seq, o.HLC, o.Task, o.Kind, o.Body))
		if o.Network != "" || o.PrevHash != "" || hex.EncodeToString(sum[:]) != o.ID {
			t.Errorf("task op %s is not a v1 op", o.ID)
		}
	}
}

// The view is a function of the log: a rebuild gives the same artifacts, versions and comments.
func TestArtifactRebuildMatchesWrites(t *testing.T) {
	t.Parallel()
	f := newArtFix(t, Options{})
	id := f.create("picture", false)
	v := f.version(id, &ArtifactBody{Picture: json.RawMessage(testPicture)})
	c := f.write(id, kindComment, &ArtifactBody{Version: v, Text: "hi"}).ID
	f.write(id, kindResolve, &ArtifactBody{Comment: c, Resolved: ptr(true)})
	f.write(id, kindRetitle, &ArtifactBody{Title: "second"})
	snap := func() string {
		a, _ := f.st.GetArtifact(t.Context(), id, true)
		vs, _ := f.st.ListArtifactVersions(t.Context(), id, true)
		cs, _ := f.st.ListArtifactComments(t.Context(), id, true)
		return fmt.Sprintf("%+v %+v %+v", a, vs[0], cs[0])
	}
	before := snap()
	if err := f.st.rebuild(context.Background()); err != nil {
		t.Fatal(err)
	}
	if after := snap(); after != before {
		t.Errorf("after a rebuild:\n%s\nbefore:\n%s", after, before)
	}
}

// checkArtifactOp, the check of a received op, takes what a write makes and refuses the rest.
func TestCheckArtifactOp(t *testing.T) {
	t.Parallel()
	f := newArtFix(t, Options{})
	id := f.create("picture", false)
	f.write(id, kindRetitle, &ArtifactBody{Title: "x"})
	ops, _ := f.st.ops(t.Context(), `SELECT `+opColumns+` FROM task_ops WHERE scope <> ''`)
	for _, o := range ops {
		if err := checkArtifactOp(o, f.st.limits); err != nil {
			t.Errorf("%s: %v", o.Kind, err)
		}
	}
	bad := *ops[0]
	bad.Body = `{"project":"p","title":"t","kind":"picture","extra":1}`
	refusedWith(t, checkArtifactOp(&bad, f.st.limits), CodeBadBody)
	bad.Kind = kindEffect
	refusedWith(t, checkArtifactOp(&bad, f.st.limits), CodeReservedKind)
	bad.Kind, bad.Scope = kindRetitle, "01JROOT"
	if err := checkArtifactOp(&bad, f.st.limits); err == nil || !strings.Contains(err.Error(), "bad_scope") {
		t.Errorf("wrong scope: %v", err)
	}
}

// BenchmarkListArtifactsPage is the ListArtifacts rpc for a page of 200 artifacts of one
// project, each with two versions: the page's heads are read in one query.
func BenchmarkListArtifactsPage(b *testing.B) {
	f := newArtFix(b, Options{})
	for range 200 {
		id := f.create("picture", false)
		v := f.version(id, &ArtifactBody{Picture: json.RawMessage(testPicture)})
		f.version(id, &ArtifactBody{Picture: json.RawMessage(testPicture), Parents: []string{v}})
	}
	srv := NewServer(f.st, nil).Artifacts()
	req := &artifactv1.ListArtifactsRequest{Project: f.project}
	b.ReportAllocs()
	for b.Loop() {
		resp, err := srv.ListArtifacts(b.Context(), req)
		if err != nil || len(resp.GetArtifacts()) != 200 || len(resp.GetArtifacts()[0].GetHeads()) != 1 {
			b.Fatalf("%d artifacts, %v", len(resp.GetArtifacts()), err)
		}
	}
}

// Export, history and watch carry task ops only: a node with a private and a shared
// artifact exports cleanly into a fresh store, and a read-only history shows no artifact op.
func TestTaskExportAndHistoryCarryTaskOpsOnly(t *testing.T) {
	t.Parallel()
	f := newArtFix(t, Options{})
	priv := f.create("picture", true)
	shared := f.create("picture", false)
	f.write(priv, kindRetitle, &ArtifactBody{Title: "secret"})
	f.write(shared, kindRetitle, &ArtifactBody{Title: "open"})

	ex, err := f.st.Export(t.Context(), &taskv1.ExportRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range ex.GetExport().GetOps() {
		if o.GetKind() == taskv1.OpKind_OP_KIND_UNSPECIFIED {
			t.Errorf("export carries an op of unknown kind: %v", o)
		}
	}
	if len(ex.GetExport().GetOps()) == 0 {
		t.Fatal("export has no task ops")
	}
	fresh := openStore(t)
	if _, err := fresh.Import(t.Context(), &taskv1.ImportRequest{Export: ex.GetExport()}); err != nil {
		t.Fatalf("import of an export with artifacts: %v", err)
	}

	h, err := f.st.ListHistory(t.Context(), &taskv1.ListHistoryRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(h.GetOps()) == 0 {
		t.Fatal("history has no task ops")
	}
	for _, o := range h.GetOps() {
		if o.GetTaskId() == priv || o.GetTaskId() == shared {
			t.Errorf("history shows an op of an artifact: %v", o)
		}
	}
}

// BenchmarkArtifactReadsBigLog is GetArtifact and ListArtifacts (200 artifacts) over a log of
// 50,000 task ops: the full view, and a caller who may not see private artifacts (whose title
// is read from the network chain).
func BenchmarkArtifactReadsBigLog(b *testing.B) {
	f := newArtFix(b, Options{})
	if _, err := f.st.db.ExecContext(b.Context(), `INSERT INTO task_ops SELECT 'x' || i, 'p', i, printf('%020d', i), 't' || i, 'task.update', '{}', NULL, 'task:' || i, 'studio', '' FROM range(50000) t(i)`); err != nil {
		b.Fatal(err)
	}
	var first string
	for range 200 {
		id := f.create("picture", false)
		f.version(id, &ArtifactBody{Picture: json.RawMessage(testPicture)})
		first = id
	}
	for _, private := range []bool{true, false} {
		name := map[bool]string{true: "full", false: "limited"}[private]
		b.Run("get/"+name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := f.st.GetArtifact(b.Context(), first, private); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run("list/"+name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if l, err := f.st.ListArtifacts(b.Context(), f.project, false, private); err != nil || len(l) != 200 {
					b.Fatalf("%d, %v", len(l), err)
				}
			}
		})
	}
}

// The title a peer holds (net_title) is set by the ops on the network chain only, the last by
// clock reading winning in any order, and a rebuild from the log gives the same value as the
// writes: private-era retitles never show, and two peers' retitles applied out of order land on
// the later one.
func TestNetTitleRebuildMatchesIncremental(t *testing.T) {
	t.Parallel()
	f := newArtFix(t, Options{Network: "studio"})
	ctx := t.Context()
	shared := f.create("picture", false) // title "T"
	// A version and a comment while shared are on the chain, the same while private are not.
	vOn := f.version(shared, &ArtifactBody{Picture: json.RawMessage(testPicture)})
	cOn := f.write(shared, kindComment, &ArtifactBody{Version: vOn, Text: "on the chain"}).ID
	f.write(shared, kindPrivate, &ArtifactBody{Private: ptr(true)})
	f.write(shared, kindRetitle, &ArtifactBody{Title: "private title"})
	vOff := f.version(shared, &ArtifactBody{Picture: json.RawMessage(testPicture), Parents: []string{vOn}})
	cOff := f.write(shared, kindComment, &ArtifactBody{Version: vOff, Text: "private"}).ID
	f.write(shared, kindPrivate, &ArtifactBody{Private: ptr(false)})
	retitled := f.create("picture", false)
	f.write(retitled, kindRetitle, &ArtifactBody{Title: "second"})
	born := f.create("picture", true) // created private: no title on the chain
	peers := f.create("picture", false)
	// Two peers retitle at once; the later reading arrives first.
	base := time.Now().Add(time.Hour).UnixMilli()
	for _, p := range []struct{ peer, title string }{{"pb", "from b"}, {"pa", "from a"}} {
		n := int64(2)
		if p.peer == "pa" {
			n = 1
		}
		o := &op{ID: "peer-" + p.peer, Peer: p.peer, Seq: 1, HLC: fmt.Sprintf(hlcFormat, base, n), Task: peers, Kind: kindRetitle,
			Body: `{"title":"` + p.title + `"}`, Scope: scopeArtifact + peers, Network: "studio"}
		if err := insertOp(ctx, f.st.db, o); err != nil {
			t.Fatal(err)
		}
		if err := applyArtifact(ctx, f.st.db, o, &ArtifactBody{Title: p.title}); err != nil {
			t.Fatal(err)
		}
	}
	titles := func() map[string][2]string {
		m := map[string][2]string{}
		rows, err := f.st.db.QueryContext(ctx, `SELECT id, COALESCE(net_title, '<none>'), title FROM artifacts`)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id, net, title string
			if err := rows.Scan(&id, &net, &title); err != nil {
				t.Fatal(err)
			}
			m[id] = [2]string{net, title}
		}
		return m
	}
	chain := func() map[string]bool {
		m := map[string]bool{}
		for _, table := range []string{"artifact_versions", "artifact_comments"} {
			rows, err := f.st.db.QueryContext(ctx, `SELECT id, on_chain FROM `+table)
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
				var id string
				var on bool
				if err := rows.Scan(&id, &on); err != nil {
					t.Fatal(err)
				}
				m[id] = on
			}
			if err := rows.Close(); err != nil {
				t.Fatal(err)
			}
		}
		return m
	}
	before, beforeChain := titles(), chain()
	for id, w := range map[string]bool{vOn: true, cOn: true, vOff: false, cOff: false} {
		if beforeChain[id] != w {
			t.Errorf("on_chain of %s = %v, want %v", id, beforeChain[id], w)
		}
	}
	want := map[string]string{shared: "T", retitled: "second", born: "<none>", peers: "from b"}
	for id, w := range want {
		if before[id][0] != w {
			t.Errorf("net_title of %s = %q, want %q", id, before[id][0], w)
		}
	}
	if before[shared][1] != "private title" || before[peers][1] != "from b" {
		t.Errorf("title: %v", before)
	}
	if err := f.st.rebuildArtifacts(ctx); err != nil {
		t.Fatal(err)
	}
	if after := chain(); !maps.Equal(beforeChain, after) {
		t.Errorf("a rebuild changed on_chain:\n before %v\n after  %v", beforeChain, after)
	}
	if after := titles(); !maps.Equal(before, after) {
		t.Errorf("a rebuild changed the titles:\n before %v\n after  %v", before, after)
	}
}

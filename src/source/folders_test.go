package source

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/protocol"
)

// ListFolders lists the folders of a folder on this machine, sorted, with the git ones
// marked; it is refused while the gateway accepts remote clients, and it stops at
// maxFolders.
func TestListFolders(t *testing.T) {
	t.Parallel()
	f := serve(t, searchFixture(t))
	root := t.TempDir()
	for _, d := range []string{"b", "a", ".hidden"} {
		if err := os.Mkdir(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "f.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, root, "init", "-q", "a")
	gittest.Git(t, root, "init", "-q", "--bare", "bare.git")
	if err := os.Symlink(filepath.Join(root, "b"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}

	list := func(q url.Values) (*sourcev1.ListFoldersResponse, int) {
		t.Helper()
		resp, _ := f.get(t, "/v1/source/folders?"+q.Encode())
		if resp.StatusCode != http.StatusOK {
			return nil, resp.StatusCode
		}
		var out sourcev1.ListFoldersResponse
		f.rest(t, "/v1/source/folders", q, &out)
		return &out, resp.StatusCode
	}
	names := func(r *sourcev1.ListFoldersResponse) string {
		s := ""
		for _, d := range r.GetFolders() {
			s += fmt.Sprintf("%s:%v ", d.GetName(), d.GetRepository())
		}
		return s
	}

	f.srv.AllowLocalFolders(false)
	if _, code := list(url.Values{"path": {root}}); code != http.StatusForbidden {
		t.Fatalf("with remote clients allowed: %d, want 403", code)
	}
	// The refusal carries folder_on_remote over gRPC and in the HTTP problem JSON.
	_, gerr := f.srv.ListFolders(context.Background(), &sourcev1.ListFoldersRequest{Path: root})
	gst := status.Convert(gerr)
	if gst.Code() != codes.PermissionDenied {
		t.Fatalf("gRPC code %v, want PermissionDenied", gst.Code())
	}
	var gotReason string
	for _, d := range gst.Details() {
		if info, ok := d.(*errdetails.ErrorInfo); ok {
			gotReason = info.GetReason()
		}
	}
	if gotReason != protocol.ReasonFolderOnRemote {
		t.Errorf("gRPC reason %q, want %s", gotReason, protocol.ReasonFolderOnRemote)
	}
	code, raw := f.sendAs(t, http.MethodGet, "/v1/source/folders?"+url.Values{"path": {root}}.Encode(), "", nil)
	if _, info := problem(t, raw); code != http.StatusForbidden || info.Reason != protocol.ReasonFolderOnRemote {
		t.Errorf("HTTP %d reason %q, want 403 %s: %s", code, info.Reason, protocol.ReasonFolderOnRemote, raw)
	}
	f.srv.AllowLocalFolders(true)

	r, _ := list(url.Values{"path": {root}})
	if got := names(r); got != "a:true b:false bare.git:true link:false " || r.GetPath() != root || r.GetParent() != filepath.Dir(root) || r.GetRepository() || r.GetTruncated() {
		t.Fatalf("%s: %s, path %s, parent %s, repository %v", root, got, r.GetPath(), r.GetParent(), r.GetRepository())
	}
	if r, _ = list(url.Values{"path": {root}, "hidden": {"true"}}); names(r) != ".hidden:false a:true b:false bare.git:true link:false " {
		t.Errorf("hidden: %s", names(r))
	}
	if r, _ = list(url.Values{"path": {filepath.Join(root, "a")}}); !r.GetRepository() || len(r.GetFolders()) != 0 {
		t.Errorf("inside a repository: %v, %s", r.GetRepository(), names(r))
	}
	home, _ := os.UserHomeDir()
	if r, _ = list(nil); r.GetPath() != filepath.Clean(home) || r.GetHome() != home {
		t.Errorf("no path: %s, home %s; want %s", r.GetPath(), r.GetHome(), home)
	}
	for _, bad := range []string{filepath.Join(root, "f.txt"), filepath.Join(root, "missing"), "relative/path"} {
		if _, code := list(url.Values{"path": {bad}}); code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", bad, code)
		}
	}

	many := t.TempDir()
	for i := range maxFolders + 1 {
		if err := os.Mkdir(filepath.Join(many, fmt.Sprintf("d%04d", i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if r, _ = list(url.Values{"path": {many}}); len(r.GetFolders()) != maxFolders || !r.GetTruncated() {
		t.Errorf("%d folders: %d listed, truncated %v", maxFolders+1, len(r.GetFolders()), r.GetTruncated())
	}
}

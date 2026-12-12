package depwatch

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/deps"
	"github.com/inorbithr/ahto/src/git"
)

// TestRunHidesSecrets starts a tool through the default runner: a secret of the
// process's environment must not reach it, a variable the caller adds must.
func TestRunHidesSecrets(t *testing.T) {
	t.Setenv("AHTO_TEST_API_TOKEN", "s3cret")
	out, err := run(context.Background(), []string{"AHTO_TEST_ADDED=1"}, "env")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "s3cret") {
		t.Errorf("the tool saw the secret:\n%s", out)
	}
	if !strings.Contains(string(out), "AHTO_TEST_ADDED=1") || !strings.Contains(string(out), "PATH=") {
		t.Errorf("the tool lost a variable:\n%s", out)
	}
}

// moved answers every request with a redirect to another host and counts the asks there.
func moved(t *testing.T) (srv *httptest.Server, elsewhere *atomic.Int32) {
	t.Helper()
	elsewhere = new(atomic.Int32)
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	t.Cleanup(other.Close)
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	return srv, elsewhere
}

// TestActionsRefuseAnotherHost: git ls-remote runs with no redirect of its own, and a
// remote that moves to another host is refused before git is asked.
func TestActionsRefuseAnotherHost(t *testing.T) {
	srv, elsewhere := moved(t)
	ran := false
	a := &Actions{Base: srv.URL, Run: func(context.Context, []string, string, ...string) ([]byte, error) {
		ran = true
		return nil, nil
	}}
	if _, err := a.Releases(t.Context(), Query{Name: "o/r"}); !errors.Is(err, git.ErrRedirectedAway) || ran || elsewhere.Load() != 0 {
		t.Errorf("err %v, git ran %v, other host asked %d times", err, ran, elsewhere.Load())
	}
	// A remote that does not move gets git with followRedirects off.
	plain := httptest.NewServer(http.NotFoundHandler())
	defer plain.Close()
	var args []string
	a = &Actions{Base: plain.URL, Run: func(_ context.Context, _ []string, _ string, as ...string) ([]byte, error) {
		args = as
		return nil, nil
	}}
	if _, err := a.Releases(t.Context(), Query{Name: "o/r"}); err != nil || len(args) < 2 || args[0] != "-c" || args[1] != NoRedirect {
		t.Errorf("err %v, git args %q", err, args)
	}
}

// TestApplyActionsRefuseAnotherHost: resolving a commit pin does the same.
func TestApplyActionsRefuseAnotherHost(t *testing.T) {
	srv, elsewhere := moved(t)
	bare, base := trainRepo(t, `{"checks": []}`)
	var calls []string
	var envs [][]string
	rep, err := Apply(t.Context(), ApplyOptions{
		Repo: "m", Source: bare, Commit: base, Dir: filepath.Join(t.TempDir(), "export"), Workspace: newWorkspace(t), Jobs: 1,
		Exec: fakeTools(&calls, &envs), Now: func() time.Time { return now }, ActionsBase: srv.URL,
		Updates: []Update{upd(deps.Actions, "actions/checkout", "v4.1.0", "v4.2.0", Minor, ".github/workflows/ci.yml")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Breakers) != 1 || !strings.Contains(rep.Breakers[0].Reason, "another host") || elsewhere.Load() != 0 {
		t.Errorf("breakers %+v, other host asked %d times", rep.Breakers, elsewhere.Load())
	}
	for _, c := range calls {
		if strings.Contains(c, "ls-remote") {
			t.Errorf("git ls-remote ran: %s", c)
		}
	}
}

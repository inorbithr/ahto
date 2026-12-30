package source

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/rs/zerolog"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/inorbithr/ahto/src/syncer"
)

const nextCommit = git.OID("00000000000000000000000000000000000000aa")

type comingServer struct {
	srv  *Server
	id   string
	call func(tool string) (cached, says bool)
}

// serveFunctions is a function server over the built-ins bs of srv. It keeps answers, as a gateway does.
func serveFunctions(t *testing.T, srv *Server, bs []function.Builtin) *function.Server {
	t.Helper()
	fns, err := function.NewServer(function.ServerOptions{Dir: t.TempDir(), Resolve: srv.FunctionResolve(), Builtins: bs, Logger: zerolog.Nop()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fns.Close(context.Background()) })
	return fns
}

// serveComing serves a small repository through the function server, kept answers included. wrap may change a built-in.
func serveComing(t *testing.T, wrap func(*Server, string, *function.Builtin)) *comingServer {
	t.Helper()
	w := fixture(t)
	gittest.Commit(t, w, "held.go", "package a\n\nfunc Held() {}\n\nfunc useHeld() { Held() }\n", "held")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlParsed(t, s, w)
	srv, err := New(s, "test", zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	if err := srv.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	z := &comingServer{srv: srv, id: srv.peek().reposOf()[0].Row.RepoID}
	bs := srv.Builtins()
	if wrap != nil {
		for i := range bs {
			wrap(srv, z.id, &bs[i])
		}
	}
	fns := serveFunctions(t, srv, bs)
	z.call = func(tool string) (bool, bool) {
		t.Helper()
		out, err := fns.Call(t.Context(), &functionv1.CallRequest{Name: tool, Repository: z.id, Args: map[string]string{"name": "Held"}})
		if err != nil {
			t.Fatal(err)
		}
		return out.GetCached(), strings.Contains(fmt.Sprint(out.GetRows()), "is being fetched")
	}
	return z
}

// setComing makes next the commit that a sync brings in for the repository, "" for none.
func setComing(srv *Server, id string, next git.OID) {
	srv.peek().repos[id].Coming = func() git.OID { return next }
}

// Every tool that says "is being fetched" says it although an answer was kept before the fetch, and no
// longer says it when the fetch failed.
func TestKeptAnswers(t *testing.T) {
	for _, tool := range []string{"explain_symbol", "impact", "relevant_tests", "similar_code", "symbol_history", "explain_change"} {
		t.Run(tool, func(t *testing.T) {
			z := serveComing(t, nil)
			_, _ = z.call(tool)
			if cached, says := z.call(tool); !cached || says {
				t.Fatalf("control: cached %v, says %v", cached, says)
			}
			setComing(z.srv, z.id, nextCommit)
			_, during := z.call(tool)
			fresh := serveComing(t, nil)
			setComing(fresh.srv, fresh.id, nextCommit)
			_, can := fresh.call(tool)
			t.Logf("says it when nothing was kept: %v; with a kept answer: %v", can, during)
			if can != during {
				t.Errorf("the kept answer from before the fetch is given and does not say that it is old")
			}
			setComing(fresh.srv, fresh.id, "")
			if cached, says := fresh.call(tool); says {
				t.Errorf("the fetch failed, and the answer (cached %v) still says that a commit is being fetched", cached)
			}
		})
	}
}

// The fetch starts after the call took its key and before it looks for a coming commit; then the fetch fails.
func TestFetchStartsWhileACallRuns(t *testing.T) {
	once := true
	z := serveComing(t, func(srv *Server, id string, b *function.Builtin) {
		if b.Name != "explain_symbol" {
			return
		}
		run := b.Run
		b.Run = func(ctx context.Context, call function.BuiltinCall) (array.RecordReader, error) {
			if once {
				once = false
				setComing(srv, id, nextCommit)
			}
			return run(ctx, call)
		}
	})
	if _, says := z.call("explain_symbol"); !says {
		t.Fatal("control: the answer does not say that a commit is being fetched")
	}
	setComing(z.srv, z.id, "")
	if cached, says := z.call("explain_symbol"); says {
		t.Errorf("nothing is being fetched any more, and the answer (cached %v) says so", cached)
	}
}

// A repository crawled with --baseline: its answers are of the default branch, and the baseline's tip is not newer.
func TestBaselineIsNotTheHead(t *testing.T) {
	for _, base := range []string{"default", "release", "v1"} {
		t.Run(base, func(t *testing.T) {
			w := gittest.Init(t)
			gittest.Commit(t, w, "a.go", "package a\n\nfunc A() {}\n", "a")
			gittest.Git(t, w, "branch", "release")
			gittest.Git(t, w, "tag", "-a", "-m", "v1", "v1")
			gittest.Commit(t, w, "b.go", "package a\n\nfunc B() {}\n", "b")
			var s lake.Settings
			s.SetDefaults()
			s.Dir = filepath.Join(t.TempDir(), "lake")
			l := laketest.OpenWrite(t, s)
			in, err := crawl.ResolveInput(l.Settings(), w)
			if err != nil {
				t.Fatal(err)
			}
			sel := crawl.Selection{AllBranches: true, Tags: []string{"*"}, Baseline: base}
			if _, err := syncer.Run(t.Context(), l, in, crawl.Options{Selection: sel, AhtoVersion: "test"}, syncer.RefreshOptions{}, zerolog.Nop()); err != nil {
				t.Fatal(err)
			}
			if err := l.Close(); err != nil {
				t.Fatal(err)
			}
			srv, err := New(s, "test", zerolog.Nop())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = srv.Close() })
			if err := srv.refresh(t.Context()); err != nil {
				t.Fatal(err)
			}
			id := srv.peek().reposOf()[0].Row.RepoID
			gittest.Commit(t, w, "c.go", "package a\n\nfunc C() {}\n", "c")
			head := git.OID(strings.TrimSpace(gittest.Git(t, w, "rev-parse", "HEAD")))
			srv.sync.AllowLocal(true)
			srv.sync.Start()
			j, err := srv.sync.Sync(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			if j = srv.waitJob(t.Context(), j, time.Minute); j.State != syncer.StateDone {
				t.Fatalf("the sync: %s %s", j.State, j.Error)
			}
			if err := srv.refresh(t.Context()); err != nil {
				t.Fatal(err)
			}
			r := srv.peek().repos[id]
			got, err := r.Head(t.Context(), "commit")
			if err != nil || got != head {
				t.Fatalf("control: the head is %s, %v; want %s", got, err, head)
			}
			if c := r.Fetching(t.Context(), got); c != "" {
				t.Errorf("the newest commit %s is here, and %s is called newer and being fetched", got[:8], c[:8])
			}
		})
	}
}

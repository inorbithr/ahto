package source

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	securityv1 "github.com/inorbithr/ahto/sdk/go/ahto/security/v1"
	"github.com/inorbithr/ahto/src/git"
)

// A lock file or project file that is too large, or has more keys than its reader can compare, is not read and listed
// with the reason. The other files count.
func TestLargeManifests(t *testing.T) {
	const lock = "[[package]]\nname = \"a\"\nversion = \"1.0.0\"\n"
	large := "[project]\ndependencies = [\"a\"]\n" + strings.Repeat("# a comment of a project file\n", 40000)
	f, repo := postureGradedFixture(t, map[string]string{
		"good/poetry.lock":    lock,
		"good/pyproject.toml": "[project]\ndependencies = [\"a\"]\n",
		"side/poetry.lock":    strings.ReplaceAll(lock, "1.0.0", "2.0.0"),
		"side/pyproject.toml": large,
		"lock/uv.lock":        lock + strings.Repeat("# a comment of a lock file that never ends\n", 200000),
		"keys/Cargo.lock":     lock + "[metadata]\n" + strings.Repeat("a = 1\n", 60000),
	})
	var p securityv1.GetPostureResponse
	f.rest(t, "/v1/security/posture", url.Values{"repo": {repo}}, &p)
	got := map[string]string{}
	for _, m := range p.GetManifests() {
		got[m.GetPath()] = m.GetError()
	}
	for path, want := range map[string]string{"good/poetry.lock": "", "side/poetry.lock": "", "side/pyproject.toml": "over the limit of 1048576",
		"lock/uv.lock": "over the limit of 8388608", "keys/Cargo.lock": "too many keys"} {
		if have, ok := got[path]; !ok || want == "" && have != "" || !strings.Contains(have, want) {
			t.Errorf("%s: %q, listed %v; want %q", path, have, ok, want)
		}
	}
	if len(got) != 5 || p.GetDependencies().GetTotal() != 2 || p.GetDependencies().GetDirect() != 1 {
		t.Errorf("%d manifests, dependencies %v; want 5, and 2 with 1 direct", len(got), p.GetDependencies())
	}
}

// The manifests of one commit have a limit together: for their bytes, each read counts, also of the same blob, and for
// the packages that are held until all are read. What is over it is named, and what came before it counts.
func TestManifestsTogether(t *testing.T) {
	var many strings.Builder
	for i := range 600000 {
		fmt.Fprintf(&many, "a%d==1\n", i)
	}
	files := map[string]string{
		"a/poetry.lock":      "[[package]]\nname = \"a\"\nversion = \"1.0.0\"\n",
		"b/requirements.txt": many.String(),
		"c/requirements.txt": many.String(),
	}
	large := strings.Repeat("# a comment\n", 8<<20/12)
	for i := range 9 {
		files[fmt.Sprintf("d%d/yarn.lock", i)] = large
	}
	f, repo := postureGradedFixture(t, files)
	var p securityv1.GetPostureResponse
	f.rest(t, "/v1/security/posture", url.Values{"repo": {repo}}, &p)
	got := map[string]string{}
	for _, m := range p.GetManifests() {
		if e := m.GetError(); e != "" {
			got[m.GetPath()] = e
		}
	}
	if len(p.GetManifests()) != 12 || !strings.Contains(got["c/requirements.txt"], "over 1000000 packages") || !strings.Contains(got["d8/yarn.lock"], "over 64 MB together") {
		t.Errorf("%d manifests, errors %v", len(p.GetManifests()), got)
	}
	if n := p.GetDependencies().GetTotal(); n == 0 {
		t.Error("nothing counted of what came before")
	}
}

// Many callers that ask for as many commits of one repository get the places for the reading of manifests and for the
// code scan in turn; the others wait, and are told to try again after a while. An answer that is kept needs no place,
// and the warm-up takes none.
func TestPlaces(t *testing.T) {
	files := map[string]string{}
	for i := range 12 {
		files[fmt.Sprintf("d%d/requirements.txt", i)] = fmt.Sprintf("a%d==1.0\n", i)
	}
	f, repo := postureGradedFixture(t, files)
	srv, x := f.srv, f.srv.Security()
	head, _, err := x.analyse(t.Context(), repo, "") // the warm-up may have read the newest one already: it is the first here
	if err != nil {
		t.Fatal(err)
	}
	commits, err := srv.peek().engine.SQL(t.Context(), "SELECT commit_oid FROM commits ORDER BY commit_oid <> '"+string(head.Commit)+"', commit_oid")
	if err != nil || len(commits.Rows) != 12 || commits.Rows[0][0] != string(head.Commit) {
		t.Fatalf("%v commits, %v", commits, err)
	}
	for _, c := range []struct {
		name   string
		places chan struct{}
		read   func(oid string, warmUp bool) error
	}{
		{"manifests", srv.manifests, func(oid string, warmUp bool) error {
			_, _, _, err := x.analyseFeeds(t.Context(), repo, oid, false, warmUp)
			return err
		}},
		{"code scan", srv.codeScans, func(oid string, warmUp bool) error {
			_, err := x.codeScan(t.Context(), repo, git.OID(oid), false, warmUp, nil)
			return err
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			oid := func(i int) string { return commits.Rows[i][0].(string) }
			if err := c.read(oid(0), false); err != nil {
				t.Fatal(err)
			}
			srv.placeWait = 50 * time.Millisecond
			for range cap(c.places) {
				c.places <- struct{}{}
			}
			if err := c.read(oid(1), false); !errors.Is(err, errReadBusy) {
				t.Errorf("without a place: %v, want %v", err, errReadBusy)
			}
			if err := c.read(oid(0), false); err != nil {
				t.Errorf("a kept answer: %v", err)
			}
			if err := c.read(oid(2), true); err != nil {
				t.Errorf("the warm-up: %v", err)
			}

			srv.placeWait = time.Minute
			var wg sync.WaitGroup
			var done atomic.Int32
			for i := 3; i < 12; i++ {
				wg.Go(func() {
					if err := c.read(oid(i), false); err != nil {
						t.Error(err)
					}
					done.Add(1)
				})
			}
			time.Sleep(200 * time.Millisecond)
			if n := done.Load(); n != 0 {
				t.Errorf("%d answers while every place is taken", n)
			}
			for range cap(c.places) {
				<-c.places
			}
			wg.Wait()
			if len(c.places) != 0 {
				t.Errorf("%d places are still taken", len(c.places))
			}
		})
	}
}

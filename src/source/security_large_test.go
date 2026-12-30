package source

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	securityv1 "github.com/inorbithr/ahto/sdk/go/ahto/security/v1"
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

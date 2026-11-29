package git

import (
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/git/gittest"
)

const (
	oidA = "1111111111111111111111111111111111111111"
	oidB = "2222222222222222222222222222222222222222"
	oidC = "3333333333333333333333333333333333333333"
)

func TestParseLsRemote(t *testing.T) {
	for _, tc := range []struct {
		name, in   string
		head       HeadState
		target     string
		headOID    OID
		format     Format
		refs       int
		defaultRef string
	}{
		{"normal", "ref: refs/heads/main\tHEAD\n" + oidA + "\tHEAD\n" + oidA + "\trefs/heads/main\n" + oidB + "\trefs/tags/v1\n" + oidC + "\trefs/tags/v1^{}\n",
			HeadNormal, "refs/heads/main", oidA, SHA1, 2, "refs/heads/main"},
		{"detached", oidB + "\tHEAD\n" + oidA + "\trefs/heads/main\n", HeadDetached, "", oidB, SHA1, 1, ""},
		{"empty", "", HeadEmpty, "", "", FormatUnknown, 0, ""},
		{"dangling", oidA + "\trefs/heads/dev\n", HeadDangling, "", "", SHA1, 1, ""},
		{"unborn", "ref: refs/heads/missing\tHEAD\n" + oidA + "\trefs/heads/dev\n", HeadDangling, "refs/heads/missing", "", SHA1, 1, ""},
		{"sha256", strings.Repeat("ab", 32) + "\trefs/heads/main\n", HeadDangling, "", "", SHA256, 1, ""},
	} {
		a, err := ParseLsRemote(strings.NewReader(tc.in))
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if a.Head != tc.head || a.HeadTarget != tc.target || a.HeadOID != tc.headOID || a.Format != tc.format || len(a.Refs) != tc.refs || a.DefaultBranch() != tc.defaultRef {
			t.Errorf("%s: got %+v", tc.name, a)
		}
	}
	a, _ := ParseLsRemote(strings.NewReader(oidB + "\trefs/tags/v1\n" + oidC + "\trefs/tags/v1^{}\n" + oidA + "\trefs/heads/main\n"))
	if a.Refs[0].Name != "refs/heads/main" {
		t.Errorf("refs are not sorted: %+v", a.Refs)
	}
	if r, ok := a.Ref("refs/tags/v1"); !ok || r.Peeled != oidC || r.Target() != oidC {
		t.Errorf("peeled tag = %+v, %v", r, ok)
	}
	if _, ok := a.Ref("refs/tags/v2"); ok {
		t.Error("Ref found a ref that is not there")
	}
	for name, bad := range map[string]string{
		"no tab":        oidA + " refs/heads/main\n",
		"short id":      "abc\trefs/heads/main\n",
		"mixed formats": oidA + "\trefs/heads/a\n" + strings.Repeat("ab", 32) + "\trefs/heads/b\n",
		"orphan peel":   oidA + "\trefs/tags/v1^{}\n",
	} {
		if _, err := ParseLsRemote(strings.NewReader(bad)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// fileRunner is a runner for local fixtures, with binary as git when given.
func fileRunner(t *testing.T, binary ...string) *Runner {
	t.Helper()
	var s Settings
	s.SetDefaults()
	if len(binary) > 0 {
		s.Binary = binary[0]
	}
	r, err := NewRunner(s, Target{Scheme: "file"})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestLsRemoteFixtures(t *testing.T) {
	ctx := t.Context()
	r := fileRunner(t)

	work := gittest.Init(t)
	c1 := gittest.Commit(t, work, "a.txt", "one\n", "one")
	gittest.Git(t, work, "tag", "-a", "v1", "-m", "v1")
	gittest.Git(t, work, "tag", "light")
	c2 := gittest.Commit(t, work, "a.txt", "two\n", "two")
	gittest.Git(t, work, "branch", "dev", c1)
	bare := gittest.Bare(t, work)

	a, err := r.LsRemote(ctx, bare, nil)
	if err != nil {
		t.Fatal(err)
	}
	if a.Head != HeadNormal || a.DefaultBranch() != "refs/heads/main" || string(a.HeadOID) != c2 || a.Format != SHA1 {
		t.Fatalf("normal: %+v", a)
	}
	v1, _ := a.Ref("refs/tags/v1")
	light, _ := a.Ref("refs/tags/light")
	if string(v1.Peeled) != c1 || v1.OID == v1.Peeled || light.Peeled != "" || string(light.OID) != c1 {
		t.Errorf("tags: v1 %+v, light %+v", v1, light)
	}
	if len(a.Refs) != 4 {
		t.Errorf("refs = %+v; want main, dev, v1 and light", a.Refs)
	}

	gittest.Git(t, bare, "update-ref", "--no-deref", "HEAD", c1)
	if a, err = r.LsRemote(ctx, bare, nil); err != nil || a.Head != HeadDetached || string(a.HeadOID) != c1 {
		t.Errorf("detached: %+v, %v", a, err)
	}

	gittest.Git(t, bare, "symbolic-ref", "HEAD", "refs/heads/missing")
	if a, err = r.LsRemote(ctx, bare, nil); err != nil || a.Head != HeadDangling || a.HeadOID != "" {
		t.Errorf("dangling: %+v, %v", a, err)
	}

	empty := gittest.Init(t, "--bare")
	if a, err = r.LsRemote(ctx, empty, nil); err != nil || a.Head != HeadEmpty || len(a.Refs) != 0 {
		t.Errorf("empty: %+v, %v", a, err)
	}

	sha := gittest.Init(t, "--object-format=sha256")
	c := gittest.Commit(t, sha, "a.txt", "one\n", "one")
	if a, err = r.LsRemote(ctx, sha, nil); err != nil || a.Format != SHA256 || string(a.HeadOID) != c || len(c) != 64 {
		t.Errorf("sha256: %+v, %v", a, err)
	}
}

func TestLsRemotePatterns(t *testing.T) {
	ctx := t.Context()
	r := fileRunner(t)
	work := gittest.Init(t)
	gittest.Commit(t, work, "a.txt", "one\n", "one")
	gittest.Git(t, work, "notes", "add", "-m", "a note")
	gittest.Git(t, work, "update-ref", "refs/pull/1/head", "HEAD")

	a, err := r.LsRemote(ctx, work, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := a.Ref("refs/notes/commits"); ok {
		t.Errorf("the default patterns list notes: %+v", a.Refs)
	}
	a, err = r.LsRemote(ctx, work, []string{"refs/notes/*", "refs/heads/*"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := a.Ref("refs/notes/commits"); !ok {
		t.Errorf("refs/notes/* did not list the notes ref: %+v", a.Refs)
	}
	if _, ok := a.Ref("refs/pull/1/head"); ok {
		t.Errorf("refs/pull/1/head was listed without a pattern: %+v", a.Refs)
	}
}

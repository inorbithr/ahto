package toolexec

import (
	"github.com/inorbithr/ahto/src/debug/rewrite"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// copyModule makes a small module with the real go.mod, go.sum, the probe SDK and the test
// app, so a test can change an SDK file without touching the checkout.
func copyModule(t *testing.T, root string) string {
	t.Helper()
	dst := t.TempDir()
	cp := func(rel string) {
		_ = filepath.WalkDir(filepath.Join(root, rel), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				t.Fatal(err)
			}
			if d.IsDir() || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			r, _ := filepath.Rel(root, p)
			b, err := os.ReadFile(p) //nolint:gosec // the checkout's own files
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(filepath.Join(dst, r)), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dst, r), b, 0o600); err != nil {
				t.Fatal(err)
			}
			return nil
		})
	}
	for _, rel := range []string{"go.mod", "go.sum", "sdk/go/probe", "src/debug/rewrite/toolexec/testdata/app"} {
		cp(rel)
	}
	return dst
}

func resetHashes() {
	hashMu.Lock()
	hashCache = map[string]string{}
	hashMu.Unlock()
}

// A change in the SDK source changes the key of a rewritten package, so the package is
// compiled again (#434). Before the fix the second build was a cache hit that kept the
// old SDK's inlined code and site layout.
func TestSDKChangeRecompilesWrappedPackage(t *testing.T) {
	if testing.Short() {
		t.Skip("builds with the go tool")
	}
	root := moduleRoot(t)
	mod := copyModule(t, root)
	// lib is rewritten and does not import the SDK itself, as most packages of a service
	// do not: nothing in its own inputs says the SDK changed.
	const lib = "src/debug/rewrite/toolexec/testdata/lib"
	for f, body := range map[string]string{
		lib + "/lib.go": "package lib\n\nfunc Add(a, b int) int {\n\tc := a + b\n\treturn c\n}\n",
		"src/debug/rewrite/toolexec/testdata/app/use.go": "package main\n\nimport \"github.com/inorbithr/ahto/" + lib + "\"\n\nvar _ = lib.Add(1, 2)\n",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(mod, f)), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(mod, f), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	wrapper := filepath.Join(dir, "probebuild")
	gobuild(t, root, nil, "-o", wrapper, "./entrypoint/probebuild")
	env := []string{"AHTO_PROBE_PACKAGES=github.com/inorbithr/ahto/src/debug/rewrite/toolexec/testdata", "AHTO_PROBE_CACHE=" + filepath.Join(dir, "exports")}
	build := func(out string) string {
		return gobuild(t, mod, env, "-toolexec", wrapper, "-x", "-o", filepath.Join(dir, out), appPkg)
	}
	compiledLib := func(log string) bool {
		for _, l := range strings.Split(log, "\n") {
			if strings.Contains(l, "/compile ") && strings.Contains(l, " -p github.com/inorbithr/ahto/"+lib+" ") {
				return true
			}
		}
		return false
	}
	build("a1")
	if compiledLib(build("a2")) {
		t.Fatal("an unchanged SDK compiled the rewritten package again")
	}
	sdk := filepath.Join(mod, "sdk/go/probe/probe.go")
	b, err := os.ReadFile(sdk) //nolint:gosec // the copy
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sdk, append(b, []byte("\n// changed\nfunc init() { _ = 1 }\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	if !compiledLib(build("a3")) {
		t.Fatal("a changed SDK file did not recompile the wrapped package")
	}
	r := newReceiver(t, workLine(t))
	if got := runApp(t, filepath.Join(dir, "a3"), r); got != "6" || len(r.hits) != 4 {
		t.Fatalf("after the change: %q, %d hits", got, len(r.hits))
	}
}

// The export table is kept across processes and builds, under one cache dir: a second
// lookup runs no go list, a changed SDK or a trimmed export file lists again.
func TestSDKExportsPersist(t *testing.T) {
	if testing.Short() {
		t.Skip("lists with the go tool")
	}
	root := moduleRoot(t)
	mod := copyModule(t, root)
	cache := filepath.Join(t.TempDir(), "exports")
	t.Setenv("AHTO_PROBE_CACHE", cache)
	resetHashes()

	first, err := sdkExports(mod)
	if err != nil || first[rewrite.SDKPath] == "" {
		t.Fatalf("first: %v %v", err, first)
	}
	if m, _ := filepath.Glob(filepath.Join(cache, "*.exports")); len(m) != 1 {
		t.Fatalf("cache files: %v", m)
	}

	// From here go is gone from PATH: only a cache hit can answer.
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte("#!/bin/sh\necho no go >&2\nexit 1\n"), 0o700); err != nil { //nolint:gosec // a test stub
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, err := exec.LookPath("go"); err != nil {
		t.Fatal(err)
	}
	resetHashes() // a new process has no memo
	again, err := sdkExports(mod)
	if err != nil || again[rewrite.SDKPath] != first[rewrite.SDKPath] {
		t.Fatalf("second lookup was not served from the cache: %v", err)
	}

	// A changed SDK file is a different key, so it asks go (the stub) again.
	f := filepath.Join(mod, "sdk/go/probe/probe.go")
	b, _ := os.ReadFile(f) //nolint:gosec // the copy
	if err := os.WriteFile(f, append(b, '\n', '/', '/', 'x', '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	resetHashes()
	if _, err := sdkExports(mod); err == nil {
		t.Fatal("a changed SDK file was served from the cache")
	}
}

package main

import (
	"debug/buildinfo"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
)

const (
	mit = "Permission is hereby granted, free of charge, to any person obtaining a copy"
	mpl = "Mozilla Public License Version 2.0\n\n1. Definitions"
)

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRenderAndAMissingText(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	write(t, a, map[string]string{
		"LICENSE": mit, "NOTICE": "the notice", "sub/deep/LICENSE": "nested text",
		"other/LICENSE": "not linked", "sub/license.go": "package sub", "LICENSES/MIT.txt": mit,
	})
	write(t, b, map[string]string{"LICENSE.md": mpl})
	sections := []section{{title: "Go modules", module: true, parts: []part{
		{Name: "example.com/a", Version: "v1.0.0", Dir: a, Packages: []string{filepath.Join(a, "sub", "deep")}},
		{Name: "github.com/Big/b", Version: "v2.0.0", Dir: b, Packages: []string{b}},
	}}}

	got, err := render("head\n", sections)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Go modules (2)", "example.com/a v1.0.0  [MIT]", "the notice", "nested text",
		"--- LICENSES/MIT.txt ---", "github.com/Big/b v2.0.0  [MPL-2.0]",
		"https://proxy.golang.org/github.com/!big/b/@v/v2.0.0.zip",
	} {
		if !strings.Contains(string(got), want) {
			t.Errorf("the file has no %q", want)
		}
	}
	for _, not := range []string{"not linked", "package sub", "example.com/a/@v"} {
		if strings.Contains(string(got), not) {
			t.Errorf("the file has %q", not)
		}
	}

	// Take one text away: the run stops and names the module. A NOTICE or a nested licence
	// does not stand in for the module's own.
	if err := os.Remove(filepath.Join(a, "LICENSE")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(a, "LICENSES")); err != nil {
		t.Fatal(err)
	}
	got, err = render("head\n", sections)
	if err == nil || !strings.Contains(err.Error(), "example.com/a v1.0.0: no licence text") {
		t.Fatalf("err = %v", err)
	}
	if got != nil {
		t.Error("a file was returned with a text missing")
	}
}

func TestWebParts(t *testing.T) {
	web := t.TempDir()
	if parts, done, err := webParts(web); err != nil || parts != nil {
		t.Fatalf("no web app: %v %v", parts, err)
	} else {
		done()
	}
	write(t, web, map[string]string{"index.html": "x"})
	if _, _, err := webParts(web); err == nil {
		t.Fatal("a web app with no package list passed")
	}
	write(t, web, map[string]string{"npm-licences.json": `[{"name":"react","version":"1.0.0","files":[{"name":"LICENSE","text":"` + mit + `"}]},{"name":"bare","version":"1.0.0","files":[]}]`})
	parts, done, err := webParts(web)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	_, err = render("", []section{{title: "npm", parts: parts}})
	if err == nil || !strings.Contains(err.Error(), "bare 1.0.0") || strings.Contains(err.Error(), "react") {
		t.Fatalf("err = %v", err)
	}
}

func TestSameModules(t *testing.T) {
	bi := &buildinfo.BuildInfo{Deps: []*debug.Module{
		{Path: "example.com/a", Version: "v1.0.0"},
		{Path: "example.com/local", Version: "v1.6.0", Replace: &debug.Module{Path: "./third_party/local", Version: "(devel)"}},
	}}
	listed := map[string]*part{"example.com/a": {Version: "v1.0.0"}, "example.com/local": {Version: "v1.6.0"}}
	if err := sameModules(bi, listed); err != nil {
		t.Fatal(err)
	}
	delete(listed, "example.com/a")
	if err := sameModules(bi, listed); err == nil || !strings.Contains(err.Error(), "example.com/a") {
		t.Fatalf("a module missing from the list: %v", err)
	}
}

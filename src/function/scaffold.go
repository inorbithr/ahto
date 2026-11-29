package function

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/inorbithr/ahto/src/function/guest"
)

// Scaffold writes a new function named name into dir, which must be missing or empty: a
// Go module of its own with a copy of package guest (so it builds without the ahto
// module), main.go, the logic and its test, function.yaml and .gitignore. It returns the
// files written, relative to dir.
func Scaffold(dir, name string) ([]string, error) {
	files := map[string]string{
		"go.mod":        scaffoldGoMod(name),
		"main.go":       fmt.Sprintf(scaffoldMain, name, name),
		"lines.go":      scaffoldLines,
		"lines_test.go": scaffoldLinesTest,
		ManifestFile:    fmt.Sprintf(scaffoldManifest, name, name, name, name, name),
		".gitignore":    "*.wasm\n",
	}
	if _, err := ParseManifest([]byte(files[ManifestFile])); err != nil {
		return nil, fmt.Errorf("function new: %w", err)
	}
	err := fs.WalkDir(guest.Source, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(guest.Source, p)
		files[path.Join("guest", p)] = string(b)
		return err
	})
	if err != nil {
		return nil, err
	}
	if ents, err := os.ReadDir(dir); err == nil && len(ents) > 0 {
		return nil, fmt.Errorf("function new: %s is not empty", dir)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("function new: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "guest"), 0o750); err != nil {
		return nil, fmt.Errorf("function new: %w", err)
	}
	var out []string
	for p, body := range files {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(p)), []byte(body), 0o600); err != nil {
			return nil, fmt.Errorf("function new: %w", err)
		}
		out = append(out, p)
	}
	slices.Sort(out)
	return out, nil
}

// scaffoldGoMod is the go.mod of a new function: the Go of this build and the protobuf
// module package guest needs, at the version ahto was built with.
func scaffoldGoMod(name string) string {
	goVersion := strings.TrimPrefix(runtime.Version(), "go")
	if i := strings.IndexByte(goVersion, '.'); i >= 0 {
		if j := strings.IndexByte(goVersion[i+1:], '.'); j >= 0 {
			goVersion = goVersion[:i+1+j]
		}
	}
	s := fmt.Sprintf("module %s\n\ngo %s\n", name, goVersion)
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, d := range info.Deps {
			if d.Path == "google.golang.org/protobuf" {
				s += fmt.Sprintf("\nrequire %s %s\n", d.Path, d.Version)
			}
		}
	}
	return s
}

const scaffoldMain = `// Command %s is a WebAssembly function over the ahto lake. Build it with
//
//	GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o %[1]s.wasm .
//
// and try it with ahto function test . (nothing is kept), then add it with
// ahto function add, or put the folder in the lake's functions folder.
package main

import (
	"errors"

	"%s/guest"
)

func init() { guest.Handle(run) }

// run gets a batch of blob ids and answers one row per blob: its lines.
func run(req *guest.Request, host guest.Host) (*guest.Batch, error) {
	var oids []string
	var lines []int64
	for _, oid := range req.Rows.Strings("blob_oid") {
		data, err := host.ReadBlob(oid)
		var e *guest.Error
		if errors.As(err, &e) && (e.Code == "too_large" || e.Code == "not_found") {
			host.Log("skip %%s: %%s", oid, e.Message)
			continue
		}
		if err != nil {
			return nil, err
		}
		oids = append(oids, oid)
		lines = append(lines, countLines(data))
	}
	return new(guest.Batch).AddStrings("blob_oid", oids).AddInt64("lines", lines), nil
}

func main() {}
`

const scaffoldLines = `package main

import "bytes"

// countLines is the logic of the function, kept apart from the host so go test runs it.
func countLines(data []byte) int64 {
	if len(data) == 0 {
		return 0
	}
	n := int64(bytes.Count(data, []byte("\n")))
	if data[len(data)-1] != '\n' {
		n++
	}
	return n
}
`

const scaffoldLinesTest = `package main

import "testing"

func TestCountLines(t *testing.T) {
	for in, want := range map[string]int64{"": 0, "a": 1, "a\n": 1, "a\nb": 2, "a\n\nb\n": 3} {
		if got := countLines([]byte(in)); got != want {
			t.Errorf("countLines(%q) = %d, want %d", in, got, want)
		}
	}
}
`

const scaffoldManifest = `# %s: a function over the ahto lake (see the ahto functions guide). Build the module
# next to this file:
#   GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o %s.wasm .
name: %s
module: %s.wasm
title: Lines per blob
description: Counts the lines of each Go blob. Change the match, the columns and run.
trigger: on_blob
input:
  match: { language: [go], max_bytes: 1MiB }
  columns: [blob_oid]
output:
  table: fn_%s
  columns: { blob_oid: varchar, lines: int64 }
grants: [blobs]
limits: { memory: 64MiB, deadline_per_batch: 5s, batch_rows: 4096 }
`

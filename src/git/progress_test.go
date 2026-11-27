package git

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/git/gittest"
)

// git's stderr splits into progress lines for fn and every other line for the error.
func TestProgressWriter(t *testing.T) {
	var lines []string
	var rest bytes.Buffer
	w := &progressWriter{fn: func(s string) { lines = append(lines, s) }, rest: &rest}
	in := "remote: Enumerating objects: 9, done.\n" +
		"Receiving objects:  44% (4/9)\rReceiving objects: 100% (9/9), done.\n" +
		"fatal: something broke\n" +
		"Resolving deltas:  50% (1/2)"
	// Written in pieces, as a pipe delivers it.
	for chunk := range slices.Chunk([]byte(in), 7) {
		if _, err := w.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	w.flush(0)
	want := []string{
		"remote: Enumerating objects: 9, done.",
		"Receiving objects:  44% (4/9)",
		"Receiving objects: 100% (9/9), done.",
		"Resolving deltas:  50% (1/2)",
	}
	if !slices.Equal(lines, want) {
		t.Errorf("progress lines %q, want %q", lines, want)
	}
	if rest.String() != "fatal: something broke\n" {
		t.Errorf("rest %q", rest.String())
	}
}

func TestWithProgressArg(t *testing.T) {
	args := []string{"fetch", "--quiet", "--no-tags"}
	if got := withProgressArg(context.Background(), slices.Clone(args)); !slices.Equal(got, args) {
		t.Errorf("without progress: %v", got)
	}
	ctx := WithProgress(context.Background(), func(string) {})
	if got := withProgressArg(ctx, slices.Clone(args)); strings.Join(got, " ") != "fetch --progress --no-tags" {
		t.Errorf("with progress: %v", got)
	}
	if WithProgress(context.Background(), nil) != context.Background() {
		t.Error("a nil func changed the context")
	}
}

// A fetch under WithProgress still fetches, reports git's lines and keeps FetchArgs as they were.
func TestFetchProgress(t *testing.T) {
	src := gittest.Init(t)
	tip := gittest.Commit(t, src, "a.txt", "a\n", "base")
	r := fileRunner(t)
	dir := mirror(t, r, SHA1)
	var lines []string
	ctx := WithProgress(t.Context(), func(s string) { lines = append(lines, s) })
	if err := r.Fetch(ctx, dir, src, headSpecs, 0); err != nil {
		t.Fatal(err)
	}
	if got := refMap(t, r, dir, "")["refs/ahto/remote/r1/heads/main"]; string(got.OID) != tip {
		t.Errorf("main = %+v, want %s", got, tip)
	}
	if !slices.Contains(FetchArgs, "--quiet") {
		t.Error("Fetch changed FetchArgs")
	}
	if !slices.ContainsFunc(lines, func(s string) bool { return strings.HasPrefix(s, "Receiving objects: 100%") }) {
		t.Errorf("progress lines %q have no receiving line", lines)
	}
}

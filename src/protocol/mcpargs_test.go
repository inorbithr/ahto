package protocol

import (
	"context"
	"encoding/json"
	"testing"
)

// TestArgSetSharedAcrossSteps walks the steps of one call (alias, scope, size options) and
// checks they read one decoded map: each sees the edit of the one before, the bytes are
// encoded only when a step changed them, and a step that replaced the bytes gets a new set.
func TestArgSetSharedAcrossSteps(t *testing.T) {
	ctx := context.Background()
	raw := json.RawMessage(`{"repository":"r","q":"x","max_bytes":2048}`)
	a, ctx := argsFor(ctx, raw)
	args, err := renameArg(a, "repository", "repo", true)
	if err != nil {
		t.Fatal(err)
	}
	b, ctx := argsFor(ctx, args)
	if b != a {
		t.Fatal("the step after the alias got a new decode")
	}
	args = withDefaultArg(b, "repo", "other") // repo is set: unchanged, and not encoded again
	if !sameBytes(args, b.raw) {
		t.Fatal("a default that changes nothing encoded the arguments again")
	}
	rest, maxBytes, skip, err := sizeOptions(b, false)
	if err != nil || maxBytes != 2048 || skip != 0 {
		t.Fatalf("size options: %v %d %d", err, maxBytes, skip)
	}
	if string(rest) != `{"q":"x","repo":"r"}` {
		t.Fatalf("rest = %s", rest)
	}
	if c, _ := argsFor(ctx, json.RawMessage(`{"q":"y"}`)); c == a {
		t.Fatal("other bytes reused the set")
	}
}

func TestArgSetKinds(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{``, `{"repo":"d"}`},
		{`null`, `{"repo":"d"}`},
		// Whitespace-only arguments are empty: they get the default (they were left alone before #866).
		{" \n\t ", `{"repo":"d"}`},
		{`{"repo":""}`, `{"repo":"d"}`},
		{`{"repo":"x"}`, `{"repo":"x"}`},
		{`[1]`, `[1]`},
		{`"s"`, `"s"`},
	} {
		if got := withDefaultArg(newArgSet(json.RawMessage(tc.in)), "repo", "d"); string(got) != tc.want {
			t.Errorf("default over %q = %s, want %s", tc.in, got, tc.want)
		}
	}
}

func TestDirectCallArgsFeedSizeOptions(t *testing.T) {
	d := directBuiltin{name: "hot_files", args: []string{"limit"}}
	out, err := d.callArgs(newArgSet(json.RawMessage(`{"repository":"r","commit":"c","limit":5,"max_bytes":4096,"skip":3}`)))
	if err != nil {
		t.Fatal(err)
	}
	rest, maxBytes, skip, err := sizeOptions(out, false)
	if err != nil || maxBytes != 4096 || skip != 3 {
		t.Fatalf("size options: %v %d %d", err, maxBytes, skip)
	}
	if string(rest) != `{"args":{"limit":"5"},"commit_oid":"c","name":"hot_files","repository":"r"}` {
		t.Fatalf("rest = %s", rest)
	}
	if _, err := d.callArgs(newArgSet(json.RawMessage(`[1]`))); err == nil {
		t.Fatal("an array was taken")
	}
}

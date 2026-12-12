package protocol

import (
	"os"
	"slices"
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// keyedTableFile is the table the TypeScript client reads. `mise run proto` rewrites it
// (go test ./src/protocol -run TestKeyedTable -update); this test fails when it is stale.
const keyedTableFile = "../../sdk/ts/client/keyed.gen.ts"

func TestKeyedTable(t *testing.T) {
	want := KeyedTableTS()
	if *update {
		if err := os.WriteFile(keyedTableFile, want, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(keyedTableFile)
	if err != nil || string(got) != string(want) {
		t.Fatalf("%s is stale (%v): run `mise run proto`", keyedTableFile, err)
	}
}

// The table is the gateway's rule, method by method: for every method this binary has linked
// (keyrule.Method reads the registry, so a method of a package no import brings is unknown to it),
// a write is in the table, a read and a sign-in are not.
func TestKeyedMethodsAgreeWithKeyedMethod(t *testing.T) {
	m := KeyedMethods()
	if len(m) == 0 {
		t.Fatal("no keyed method")
	}
	known := 0
	for _, rpc := range CatalogRpcs() {
		full := rpc.Method.Parent().FullName()
		name := "/" + string(full) + "/" + string(rpc.Method.Name())
		if _, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(string(full) + "." + string(rpc.Method.Name()))); err != nil {
			continue
		}
		known++
		if KeyedMethod(name) != slices.Contains(m, name) {
			t.Errorf("%s: table and KeyedMethod disagree", name)
		}
	}
	if known == 0 {
		t.Fatal("no method known to the registry")
	}
}

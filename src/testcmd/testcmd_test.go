package testcmd

import (
	"reflect"
	"testing"

	"github.com/inorbithr/ahto/src/filerole"
)

func TestRunner(t *testing.T) {
	for cmd, want := range map[string]string{
		"go test ./a/":                         filerole.RunnerGo,
		"pytest a/test_b.py":                   filerole.RunnerPython,
		"cargo test":                           filerole.RunnerRust,
		"cd web && npx jest a.test.ts":         filerole.RunnerJS,
		"mvn test -Dtest=FooTest":              filerole.RunnerJava,
		"cd app && gradle test --tests 'Foo'":  filerole.RunnerJava,
		"cd t && dotnet test --filter 'X~Foo'": filerole.RunnerCSharp,
		"ctest -R foo_test":                    filerole.RunnerC,
		"cargo testing":                        "",
		"make test":                            "",
		"cd web":                               "",
	} {
		if got := Runner(cmd); got != want {
			t.Errorf("Runner(%q) = %q, want %q", cmd, got, want)
		}
	}
}

func TestParseCargo(t *testing.T) {
	got, ok := ParseCargo("cargo test --manifest-path crates/x/Cargo.toml --test api it_subs")
	if !ok || got != (CargoTest{Dir: "crates/x", Stem: "api", Name: "it_subs"}) {
		t.Errorf("ParseCargo = %+v, %v", got, ok)
	}
	if got, ok := ParseCargo("cargo test"); !ok || got != (CargoTest{}) {
		t.Errorf("ParseCargo(whole) = %+v, %v", got, ok)
	}
	if _, ok := ParseCargo("go test ./a/"); ok {
		t.Error("ParseCargo accepted a go command")
	}
}

// A -t title is not the file: the old reader took the last field, so a title command gave the
// file "one'".
func TestParseNpx(t *testing.T) {
	got, ok := ParseNpx("cd web && npx jest a.test.ts -t 'renders one'")
	if !ok || got.Dir != "web" || got.File != "a.test.ts" || !reflect.DeepEqual(got.Runner, []string{"jest"}) {
		t.Errorf("ParseNpx(title) = %+v, %v", got, ok)
	}
	got, ok = ParseNpx("npx vitest run x/a.test.ts")
	if !ok || got.Dir != "" || got.File != "x/a.test.ts" || !reflect.DeepEqual(got.Runner, []string{"vitest", "run"}) {
		t.Errorf("ParseNpx = %+v, %v", got, ok)
	}
	if _, ok := ParseNpx("pytest a.py"); ok {
		t.Error("ParseNpx accepted a pytest command")
	}
}

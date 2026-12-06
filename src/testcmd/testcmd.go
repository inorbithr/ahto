// Package testcmd is the one definition of the command line that runs a test, the format
// relevant_tests builds in SQL (src/source) and `ahto check affected` reads back (src/check).
// The builder uses the constants, the reader the parsers, and a contract test in src/source
// runs every runner's command through Runner, so a change to one side that the other cannot
// read fails a test instead of breaking silently (issue 921).
package testcmd

import (
	"path"
	"strings"

	"github.com/inorbithr/ahto/src/filerole"
)

// The words of a command, in the order a command is written:
//
//	go test ./<dir> [-run '^<Test>$']
//	pytest <file>[::<node>]
//	cargo test [--manifest-path <crate>/Cargo.toml] [--test <stem>] [<name>]
//	[cd <package> && ]npx <runner> <file> [-t '<title>']
//	[cd <project> && ]gradle test --tests '*.<Class>[.<method>]'   (mvn test -Dtest=<Class>[#<method>])
//	[cd <project> && ]dotnet test --filter 'FullyQualifiedName~<Class>[.<method>]'
//	[cd <folder> && ]ctest -R <file stem>
const (
	GoTest       = "go test "
	GoRun        = " -run "
	Pytest       = "pytest "
	Cargo        = "cargo test"
	ManifestPath = " --manifest-path "
	CargoToml    = "Cargo.toml"
	CargoTarget  = " --test "
	Npx          = "npx "
	Cd           = "cd "
	And          = " && "
	NpxTitle     = " -t "
	MvnTest      = "mvn test -Dtest="
	GradleTest   = "gradle test --tests "
	DotnetTest   = "dotnet test --filter "
	Ctest        = "ctest -R "
)

// Runner says which runner the command cmd is for (a filerole.Runner constant), or "" for a
// command in no known format. It reads the command the way check affected does.
func Runner(cmd string) string {
	cmd = trimCd(cmd)
	switch {
	case strings.HasPrefix(cmd, GoTest):
		return filerole.RunnerGo
	case strings.HasPrefix(cmd, Pytest):
		return filerole.RunnerPython
	case cmd == Cargo || strings.HasPrefix(cmd, Cargo+" "):
		return filerole.RunnerRust
	case strings.HasPrefix(cmd, Npx):
		return filerole.RunnerJS
	case strings.HasPrefix(cmd, MvnTest), strings.HasPrefix(cmd, GradleTest):
		return filerole.RunnerJava // also Kotlin: one gradle or mvn command for both
	case strings.HasPrefix(cmd, DotnetTest):
		return filerole.RunnerCSharp
	case strings.HasPrefix(cmd, Ctest):
		return filerole.RunnerC // also C++
	}
	return ""
}

// trimCd drops a leading `cd <dir> && `.
func trimCd(cmd string) string {
	if strings.HasPrefix(cmd, Cd) {
		if _, rest, ok := strings.Cut(cmd, And); ok {
			return rest
		}
	}
	return cmd
}

// CargoTest is a parsed cargo command: the crate folder ("" at the root), the integration
// test target (tests/<stem>.rs) or "", and the test name or "" for the whole target.
type CargoTest struct{ Dir, Stem, Name string }

// ParseCargo reads a command of the cargo format.
func ParseCargo(cmd string) (CargoTest, bool) {
	f := strings.Fields(cmd)
	if len(f) < 2 || f[0] != "cargo" || f[1] != "test" {
		return CargoTest{}, false
	}
	var c CargoTest
	for i := 2; i < len(f); i++ {
		switch {
		case f[i] == strings.TrimSpace(ManifestPath) && i+1 < len(f):
			i++
			if d := path.Dir(f[i]); d != "." {
				c.Dir = d
			}
		case f[i] == strings.TrimSpace(CargoTarget) && i+1 < len(f):
			i++
			c.Stem = f[i]
		default:
			c.Name = f[i]
		}
	}
	return c, true
}

// NpxTest is a parsed npx command: the package folder ("" at the root), the runner words
// (vitest run, jest) and the file, relative to the package.
type NpxTest struct {
	Dir    string
	Runner []string
	File   string
}

// ParseNpx reads a command of the npx format ([cd <package> && ]npx <runner> <file>).
func ParseNpx(cmd string) (NpxTest, bool) {
	if i := strings.Index(cmd, NpxTitle); i >= 0 { // a -t '<title>' filter is not part of the file
		cmd = cmd[:i]
	}
	f := strings.Fields(cmd)
	dir := ""
	if len(f) >= 4 && f[0] == strings.TrimSpace(Cd) && f[2] == strings.TrimSpace(And) {
		dir, f = f[1], f[3:]
	}
	if len(f) < 3 || f[0] != strings.TrimSpace(Npx) {
		return NpxTest{}, false
	}
	return NpxTest{Dir: dir, Runner: f[1 : len(f)-1], File: f[len(f)-1]}, true
}

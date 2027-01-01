package query

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func lists(locks ...string) *acceptedLists {
	l := &acceptedLists{locks: map[string]bool{}, by: map[string][]map[string]*accepted{}}
	for _, lock := range locks {
		l.locks[lock] = true
	}
	return l
}

func (l *acceptedLists) ids(lock string) []string {
	var out []string
	for _, m := range l.by[lock] {
		for id := range m {
			out = append(out, strings.TrimPrefix(id, "RUSTSEC-2026-"))
		}
	}
	slices.Sort(out)
	return out
}

// The one form of a script that is applied, as agave has it (ci/do-audit.sh, 2026-12-24).
const twoLists = `#!/usr/bin/env bash

set -e

here="$(dirname "$0")"
src_root="$(readlink -f "${here}/..")"

cd "${src_root}"

# cargo-audit has no way to do this nicely
dep_tree_filter="grep -Ev '│|└|├|─'"

while [[ -n $1 ]]; do
  if [[ $1 = "--display-dependency-trees" ]]; then
    dep_tree_filter="cat"
    shift
  fi
done

default_args=(
  # crate: one
  # no fixed upgrade for us yet
  --ignore RUSTSEC-2026-0001

  # crate: two
  --ignore RUSTSEC-2026-0002
)

xtask_args=(
  --ignore RUSTSEC-2026-0003 # only the task runner
)

lock_files="$(git ls-files ':**Cargo.lock')"

for lock_file in $lock_files; do
  args=()
  case "$lock_file" in
  ci/xtask/Cargo.lock)
    args=("${xtask_args[@]}")
    ;;
  *)
    args=("${default_args[@]}")
    ;;
  esac

  echo "--- [$lock_file]: cargo audit ${args[*]}"

  set +e
  (
    cd "$(dirname "$lock_file")"
    cargo audit --color always "${args[@]}" </dev/null
  ) | $dep_tree_filter
  pipeline_status=("${PIPESTATUS[@]}")
  set -e

  exit_code="${pipeline_status[0]}"
  if [[ $exit_code -ne 0 ]]; then
    exit "$exit_code"
  fi
done
`

func TestAcceptedScript(t *testing.T) {
	l := lists("Cargo.lock", "ci/xtask/Cargo.lock", "dev/Cargo.lock", "a b/Cargo.lock")
	l.script("ci/do-audit.sh", []byte(twoLists))
	for lock, want := range map[string]string{"Cargo.lock": "0001 0002", "dev/Cargo.lock": "0001 0002", "ci/xtask/Cargo.lock": "0003", "a b/Cargo.lock": ""} {
		if got := strings.Join(l.ids(lock), " "); got != want {
			t.Errorf("%s = %q, want %q", lock, got, want)
		}
	}
	if len(l.warnings) != 0 {
		t.Errorf("warnings %v", l.warnings)
	}
	if got := l.find("Cargo.lock", "RUSTSEC-2026-0001"); got == nil || got.text != "ci/do-audit.sh:23: crate: one no fixed upgrade for us yet" {
		t.Errorf("entry = %v", got)
	}
	if got := l.find("ci/xtask/Cargo.lock", "RUSTSEC-2026-0003"); got == nil || got.text != "ci/do-audit.sh:30: only the task runner" {
		t.Errorf("entry = %v", got)
	}

	refused := func(name, file, src string) {
		t.Helper()
		l := lists("Cargo.lock", "ci/xtask/Cargo.lock")
		l.script(file, []byte(src))
		if l.n != 0 || len(l.by) != 0 || len(l.warnings) != 1 || !strings.Contains(l.warnings[0], "does not apply them from a script") {
			t.Errorf("%s: applied %d, warnings %v", name, l.n, l.warnings)
		}
	}
	// Every other script or CI file, whatever it does, applies nothing and says so.
	for name, src := range map[string]string{
		"plain":     "cargo audit --ignore RUSTSEC-2026-0001\n",
		"workflow":  "steps:\n  - run: cargo audit --ignore=RUSTSEC-2026-0005\n",
		"step name": "steps:\n  - name: cargo audit --ignore RUSTSEC-2026-0001\n    run: make\n",
		"heredoc":   "cat <<X\ncargo audit --ignore RUSTSEC-2026-0001\nX\n",
		"env":       "env -C sub cargo audit --ignore RUSTSEC-2026-0001\n",
	} {
		refused(name, "ci/a.sh", src)
	}
	// One line more, less or other at any place, and the form is not the form.
	for i, line := range strings.Split(twoLists, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed == "" || trimmed[0] == '#' && i > 0 || strings.HasPrefix(trimmed, "--ignore") {
			continue
		}
		lines := strings.Split(twoLists, "\n")
		refused(fmt.Sprintf("without line %d", i+1), "ci/a.sh", strings.Join(slices.Delete(slices.Clone(lines), i, i+1), "\n"))
		for _, more := range []string{"continue", "break", "exit 0", "cd sub", "pushd sub", "if false; then", "default_args=()", "args=()", "default_args+=(--ignore RUSTSEC-2026-0009)", "cargo audit", "true &&"} {
			refused(fmt.Sprintf("%q before line %d", more, i+1), "ci/a.sh", strings.Join(slices.Insert(slices.Clone(lines), i, more), "\n"))
		}
		refused(fmt.Sprintf("line %d goes on", i+1), "ci/a.sh", strings.Join(slices.Replace(slices.Clone(lines), i, i+1, line+" \\"), "\n"))
		refused(fmt.Sprintf("line %d with a carriage return", i+1), "ci/a.sh", strings.Join(slices.Replace(slices.Clone(lines), i, i+1, line+"\r"), "\n"))
	}
	for name, r := range map[string][2]string{
		"glob arm":       {"ci/xtask/Cargo.lock)", "ci/*)"},
		"unknown arm":    {"ci/xtask/Cargo.lock)", "xtask/Cargo.lock)"},
		"two on a line":  {"--ignore RUSTSEC-2026-0002", "--ignore RUSTSEC-2026-0002 --ignore RUSTSEC-2026-0003"},
		"no list":        {`args=("${xtask_args[@]}")`, `args=("${other[@]}")`},
		"arm does two":   {`args=("${xtask_args[@]}")`, `args=("${xtask_args[@]}"); cd ci`},
		"one name twice": {"dep_tree_filter", "lock_file"},
		"list is a name": {"xtask_args", "exit_code"},
		"bash's own $_":  {"dep_tree_filter", "_"},
		"upper case":     {"dep_tree_filter", "IFS"},
		"other shell":    {"#!/usr/bin/env bash", "#!/bin/sh"},
		"audit --file":   {`--color always "`, `--file x --color always "`},
	} {
		src := strings.ReplaceAll(twoLists, r[0], r[1])
		if src == twoLists {
			t.Fatalf("%s changes nothing", name)
		}
		refused(name, "ci/a.sh", src)
	}
	refused("not one below the root", "ci/deep/a.sh", twoLists)
	refused("in the root", "a.sh", twoLists)

	// A second script of the form is not joined with the first.
	l = lists("Cargo.lock", "ci/xtask/Cargo.lock")
	l.script("ci/a.sh", []byte(twoLists))
	l.script("ci/b.sh", []byte(strings.ReplaceAll(twoLists, "0002", "0007")))
	if got := strings.Join(l.ids("Cargo.lock"), " "); got != "0001 0002" || len(l.warnings) != 1 {
		t.Errorf("two scripts = %q %v", got, l.warnings)
	}
	// A comment is no command.
	l = lists("Cargo.lock")
	l.script("ci/a.sh", []byte("# cargo audit --ignore RUSTSEC-2026-0001\n"))
	if l.n != 0 || len(l.warnings) != 0 {
		t.Errorf("comment: %d %v", l.n, l.warnings)
	}
}

// What a hostile project can write costs what its size costs.
func TestAcceptedIsBounded(t *testing.T) {
	var locks []string
	for i := range 5000 {
		locks = append(locks, fmt.Sprintf("d%d/Cargo.lock", i))
	}
	comments := strings.Repeat("  # why\n", 60000)
	var listed, quoted strings.Builder
	for i := range MaxVEXRecords {
		fmt.Fprintf(&listed, "  --ignore RUSTSEC-2026-%05d\n", i)
		fmt.Fprintf(&quoted, "\"RUSTSEC-2026-%05d\",", i)
	}
	start := time.Now()
	l := lists(append(locks, "ci/xtask/Cargo.lock")...)
	l.script("ci/a.sh", []byte(strings.Replace(twoLists, "  --ignore RUSTSEC-2026-0001\n", comments+listed.String(), 1)))
	l.tomlIgnore("d0/deny.toml", "d0/Cargo.lock", []byte("[advisories]\nignore = [\n"+comments+quoted.String()+"\n]\n"), true, time.Now())
	if len(l.by) != len(locks)+1 || l.n != MaxVEXRecords+1 {
		t.Fatalf("lists of %d lock files, %d entries", len(l.by), l.n)
	}
	fs := make([]Finding, 1000)
	for i := range fs {
		fs[i] = Finding{Kind: KindDependency, Ecosystem: "crates.io", Records: []Record{{ID: "RUSTSEC-2026-0002", Matched: true}}, Paths: locks}
	}
	l.apply(t.Context(), fs)
	if fs[0].Aside == "" {
		t.Error("not set aside")
	}
	// Seconds, not minutes: one of these alone took 22 s for a fifth of the ids and locks.
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("took %s", took)
	}
}

// find returns the entry of id for a lock file.
func (l *acceptedLists) find(lock, id string) *accepted {
	if on := l.covers(lock, []string{id}, nil); len(on) == 1 {
		return on[0]
	}
	return nil
}

func TestAcceptedToml(t *testing.T) {
	l := lists("Cargo.lock")
	l.tomlIgnore(".cargo/audit.toml", "Cargo.lock", []byte(`[advisories]
# we do not parse untrusted input with it
ignore = [
  "RUSTSEC-2026-0001", # reviewed
  # "RUSTSEC-2026-0002",
  "RUSTSEC-2026-9999",
]
`), false, time.Now())
	if got := strings.Join(l.ids("Cargo.lock"), " "); got != "0001 9999" || len(l.warnings) != 0 {
		t.Fatalf("audit.toml = %q %v", got, l.warnings)
	}
	if got := l.find("Cargo.lock", "RUSTSEC-2026-0001").text; got != ".cargo/audit.toml:4: reviewed" {
		t.Errorf("entry = %q", got)
	}

	l = lists("Cargo.lock")
	l.tomlIgnore("deny.toml", "Cargo.lock", []byte(`[advisories]
ignore = [
  "RUSTSEC-2026-0001",
  { id = "RUSTSEC-2026-0002", reason = "not reachable" },
  { id = "RUSTSEC-2026-0003", expiry = "2000-01-01" },
  { id = "RUSTSEC-2026-0004", allow = ["x"] },
  { crate = "old@1.0.0", reason = "yanked" },
  "other@0.1.0",
]
`), true, time.Now())
	if got := strings.Join(l.ids("Cargo.lock"), " "); got != "0001 0002" || len(l.warnings) != 2 {
		t.Fatalf("deny.toml = %q %v", got, l.warnings)
	}
	if got := l.find("Cargo.lock", "RUSTSEC-2026-0002").text; got != "deny.toml:4: not reachable" {
		t.Errorf("entry = %q", got)
	}

	// A broken file and too many entries are warnings.
	l = lists("Cargo.lock")
	l.tomlIgnore("deny.toml", "Cargo.lock", []byte("[advisories\nignore = ["), true, time.Now())
	many := "[advisories]\nignore=["
	for i := range MaxVEXRecords + 1 {
		many += fmt.Sprintf("\"RUSTSEC-2026-%04d\",", i)
	}
	l.tomlIgnore("deny.toml", "Cargo.lock", []byte(many+"]"), true, time.Now())
	if l.n != 0 || len(l.warnings) != 2 || !strings.Contains(l.warnings[0], "deny.toml: not read") {
		t.Fatalf("broken: %d %v", l.n, l.warnings)
	}
}

func TestAcceptedApply(t *testing.T) {
	l := lists("Cargo.lock", "sub/Cargo.lock")
	l.by["Cargo.lock"] = append(l.by["Cargo.lock"], map[string]*accepted{"RUSTSEC-2026-0001": newAccepted("deny.toml", 3, "\x1b[31mred")})
	f := func(id string, kev bool, paths ...string) Finding {
		return Finding{Kind: KindDependency, Ecosystem: "crates.io", Advisory: Advisory{ID: id, KEV: kev}, Paths: paths,
			Records: []Record{{ID: id, Matched: true}}}
	}
	with := func(id string, matched bool) Finding {
		x := f("GHSA-x", false, "Cargo.lock")
		x.Also = []string{id}
		x.Records = append(x.Records, Record{ID: id, Matched: matched})
		return x
	}
	two := with("RUSTSEC-2026-0002", true)
	two.Records = append(two.Records, Record{ID: "RUSTSEC-2026-0001", Matched: true})
	// The flaw's record of another crate: in Also, but no record of this package.
	other := f("RUSTSEC-2026-0001", false, "Cargo.lock")
	other.Also = []string{"RUSTSEC-2026-0002"}
	otherRange := f("RUSTSEC-2026-0001", false, "Cargo.lock")
	otherRange.Records = append(otherRange.Records, Record{ID: "RUSTSEC-2026-0002"})
	fs := []Finding{
		f("RUSTSEC-2026-0001", false, "Cargo.lock"),
		with("RUSTSEC-2026-0001", true), // a twin of another database
		other,
		otherRange,
		f("RUSTSEC-2026-0001", true, "Cargo.lock"),                    // known exploited
		f("RUSTSEC-2026-0001", false, "Cargo.lock", "sub/Cargo.lock"), // one lock is not covered
		f("RUSTSEC-2026-0002", false, "Cargo.lock"),                   // not listed
		two,                              // both match, one is not listed
		with("RUSTSEC-2026-0001", false), // the listed one does not match this version
	}
	fs[0].Fixed = "2.0.0" // a known fix does not lapse the project's list
	l.apply(t.Context(), fs)
	var got []bool
	for _, x := range fs {
		got = append(got, x.Aside == AsideAcceptedByProject)
	}
	if !slices.Equal(got, []bool{true, true, true, true, false, false, false, false, false}) {
		t.Fatalf("aside = %v", got)
	}
	// With the second id on another tool's list each tool still reports one of the two.
	l.by["Cargo.lock"] = append(l.by["Cargo.lock"], map[string]*accepted{"RUSTSEC-2026-0002": newAccepted("audit.toml", 1, "")})
	if l.apply(t.Context(), fs[7:8]); fs[7].Aside != "" {
		t.Error("two lists add up")
	}
	l.by["Cargo.lock"][1]["RUSTSEC-2026-0001"] = newAccepted("audit.toml", 2, "")
	if l.apply(t.Context(), fs[7:8]); fs[7].AsideReason != "audit.toml:1; audit.toml:2" && fs[7].AsideReason != "audit.toml:2; audit.toml:1" {
		t.Errorf("one list with both: %q", fs[7].AsideReason)
	}
	if strings.ContainsRune(fs[0].AsideReason, '\x1b') || !strings.HasPrefix(fs[0].AsideReason, "deny.toml:3: ") {
		t.Errorf("reason = %q", fs[0].AsideReason)
	}
}

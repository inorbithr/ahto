package query

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func lists(locks ...string) *acceptedLists {
	return &acceptedLists{locks: locks, by: map[string]map[string]accepted{}}
}

func (l *acceptedLists) ids(lock string) []string {
	var out []string
	for id := range l.by[lock] {
		out = append(out, strings.TrimPrefix(id, "RUSTSEC-2026-"))
	}
	slices.Sort(out)
	return out
}

// The form of a script with one list for one lock file and another for all others.
const twoLists = `#!/usr/bin/env bash
set -eo pipefail
cd "${src_root}"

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
  (
    cd "$(dirname "$lock_file")"
    cargo audit --color always "${args[@]}" </dev/null
  ) | $filter
done
`

func TestAcceptedScript(t *testing.T) {
	l := lists("Cargo.lock", "ci/xtask/Cargo.lock", "dev/Cargo.lock")
	l.script("ci/do-audit.sh", []byte(twoLists))
	for lock, want := range map[string]string{"Cargo.lock": "0001 0002", "dev/Cargo.lock": "0001 0002", "ci/xtask/Cargo.lock": "0003"} {
		if got := strings.Join(l.ids(lock), " "); got != want {
			t.Errorf("%s = %q, want %q", lock, got, want)
		}
	}
	if len(l.warnings) != 0 {
		t.Errorf("warnings %v", l.warnings)
	}
	if got := l.by["Cargo.lock"]["RUSTSEC-2026-0001"].String(); got != "ci/do-audit.sh:8: crate: one no fixed upgrade for us yet" {
		t.Errorf("entry = %q", got)
	}
	if got := l.by["ci/xtask/Cargo.lock"]["RUSTSEC-2026-0003"].String(); got != "ci/do-audit.sh:14: only the task runner" {
		t.Errorf("entry = %q", got)
	}

	direct := "steps:\n  - run: cargo audit --ignore RUSTSEC-2026-0004 \\\n      --ignore=RUSTSEC-2026-0005\n"
	l = lists("Cargo.lock", "sub/Cargo.lock")
	l.script(".github/workflows/audit.yml", []byte(direct))
	if got := strings.Join(l.ids("Cargo.lock"), " "); got != "0004 0005" || len(l.ids("sub/Cargo.lock")) != 0 || len(l.warnings) != 0 {
		t.Errorf("direct = %q %v %v", got, l.ids("sub/Cargo.lock"), l.warnings)
	}

	// Scopes that are not certain apply nothing and say so.
	for name, src := range map[string]string{
		"cd":           "cd sub\ncargo audit --ignore RUSTSEC-2026-0001\n",
		"file":         "cargo audit --file sub/Cargo.lock --ignore RUSTSEC-2026-0001\n",
		"variable":     "ID=RUSTSEC-2026-0001\nargs=(--ignore RUSTSEC-2026-0001)\ncargo audit \"${args[@]}\"\n",
		"glob arm":     strings.Replace(twoLists, "ci/xtask/Cargo.lock)", "ci/*)", 1),
		"unknown arm":  strings.Replace(twoLists, "ci/xtask/Cargo.lock)", "xtask/Cargo.lock)", 1),
		"appended":     strings.Replace(twoLists, "lock_files=", "default_args+=(--ignore RUSTSEC-2026-0009)\nlock_files=", 1),
		"other cd":     strings.Replace(twoLists, `cd "$(dirname "$lock_file")"`, `cd ci`, 1),
		"arm does two": strings.Replace(twoLists, `args=("${xtask_args[@]}")`, `args=("${xtask_args[@]}"); cd ci`, 1),
	} {
		l := lists("Cargo.lock", "ci/xtask/Cargo.lock")
		l.script("a.sh", []byte(src))
		if l.n != 0 || len(l.warnings) == 0 {
			t.Errorf("%s: applied %d, warnings %v", name, l.n, l.warnings)
		}
	}
	// A comment or an echo is no command.
	l = lists("Cargo.lock")
	l.script("a.sh", []byte("# cargo audit --ignore RUSTSEC-2026-0001\n"))
	if l.n != 0 || len(l.warnings) != 0 {
		t.Errorf("comment: %d %v", l.n, l.warnings)
	}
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
	if got := l.by["Cargo.lock"]["RUSTSEC-2026-0001"].String(); got != ".cargo/audit.toml:4: reviewed" {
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
	if got := l.by["Cargo.lock"]["RUSTSEC-2026-0002"].String(); got != "deny.toml:4: not reachable" {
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
	l.add("Cargo.lock", "RUSTSEC-2026-0001", accepted{"deny.toml", 3, "\x1b[31mred"})
	f := func(id string, kev bool, paths ...string) Finding {
		return Finding{Kind: KindDependency, Ecosystem: "crates.io", Advisory: Advisory{ID: id, KEV: kev}, Paths: paths}
	}
	twin := f("GHSA-x", false, "Cargo.lock")
	twin.Also = []string{"RUSTSEC-2026-0001"}
	fs := []Finding{
		f("RUSTSEC-2026-0001", false, "Cargo.lock"),
		twin,
		f("RUSTSEC-2026-0001", true, "Cargo.lock"),                    // known exploited
		f("RUSTSEC-2026-0001", false, "Cargo.lock", "sub/Cargo.lock"), // one lock is not covered
		f("RUSTSEC-2026-0002", false, "Cargo.lock"),                   // not listed
	}
	fs[0].Fixed = "2.0.0" // a known fix does not lapse the project's list
	l.apply(fs)
	var got []bool
	for _, x := range fs {
		got = append(got, x.Aside == AsideAcceptedByProject)
	}
	if !slices.Equal(got, []bool{true, true, false, false, false}) {
		t.Fatalf("aside = %v", got)
	}
	if strings.ContainsRune(fs[0].AsideReason, '\x1b') || !strings.HasPrefix(fs[0].AsideReason, "deny.toml:3: ") {
		t.Errorf("reason = %q", fs[0].AsideReason)
	}
}

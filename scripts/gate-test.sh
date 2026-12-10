#!/usr/bin/env bash
# Proof for gate.sh: run=true when every named variable is set, run=false and names only
# (never values) when one is empty or unset.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
t="$(mktemp -d)"
trap 'rm -rf "$t"' EXIT
run() { GITHUB_OUTPUT="$t/out" GITHUB_STEP_SUMMARY="$t/sum" "$here/gate.sh" "$@" >"$t/log" 2>&1; }

: >"$t/out"; : >"$t/sum"
A=secret-value-a B=secret-value-b run "test gate" A B
grep -qx 'run=true' "$t/out" || { echo "FAIL: all set did not give run=true" >&2; exit 1; }
[ ! -s "$t/sum" ] || { echo "FAIL: summary written when nothing is missing" >&2; exit 1; }

: >"$t/out"
A=secret-value-a B= run "test gate" A B C
grep -qx 'run=false' "$t/out" || { echo "FAIL: missing did not give run=false" >&2; exit 1; }
grep -q 'B C' "$t/sum" || { echo "FAIL: summary lacks the missing names" >&2; exit 1; }
if grep -q 'secret-value' "$t/log" "$t/sum"; then echo "FAIL: a value was printed" >&2; exit 1; fi
# A name that is not an identifier fails loudly with ::error:: naming it, never a bash crash.
for bad in " A" 'A\' "A-B" ""; do
  : >"$t/out"
  if A=x run "test gate" A "$bad"; then echo "FAIL: bad name '$bad' accepted" >&2; exit 1; fi
  grep -q '^::error::' "$t/log" || { echo "FAIL: no ::error:: for bad name '$bad'" >&2; exit 1; }
  grep -q 'invalid variable name' "$t/log" && { echo "FAIL: bash crashed on '$bad'" >&2; exit 1; }
  [ ! -s "$t/out" ] || { echo "FAIL: run= written for bad name '$bad'" >&2; exit 1; }
done

# The real calls: take every gate.sh step out of release.yml the way YAML reads it (a plain
# scalar folds its lines with spaces, a | block keeps them), run the run: text with every named
# variable set, and require run=true. A folded "\\" line used to break the names. No PyYAML:
# CI has only the standard library.
command -v python3 >/dev/null || { echo "gate-test.sh: python3 missing" >&2; exit 1; }
python3 - "$here/.." "$t" <<'PY'
import os, re, subprocess, sys
root, t = sys.argv[1], sys.argv[2]
lines = open(f"{root}/.github/workflows/release.yml").read().split("\n")
runs = []
for i, line in enumerate(lines):
    m = re.match(r"^(\s*)(?:- )?run:\s*(.*)$", line)
    if not m:
        continue
    ind = len(m.group(1)) + (2 if line.lstrip().startswith("- ") else 0)
    body = []
    for nxt in lines[i + 1:]:
        if nxt.strip() and len(nxt) - len(nxt.lstrip()) <= ind:
            break
        body.append(nxt)
    if m.group(2).startswith("|"):
        pad = min((len(x) - len(x.lstrip()) for x in body if x.strip()), default=0)
        runs.append("\n".join(x[pad:] for x in body))
    else:
        runs.append(" ".join([m.group(2)] + [x.strip() for x in body]))
n = 0
for run in runs:
    if "scripts/gate.sh" not in run:
        continue
    n += 1
    names = set(re.findall(r"\b[A-Z][A-Z0-9_]{3,}\b", run.split("gate.sh", 1)[1]))
    env = dict(os.environ, GITHUB_OUTPUT=f"{t}/wf-out", GITHUB_STEP_SUMMARY=f"{t}/wf-sum")
    env.update({v: "x" for v in names})
    open(f"{t}/wf-out", "w").close()
    r = subprocess.run(["bash", "-c", run], env=env, capture_output=True, text=True, cwd=root)
    if r.returncode != 0 or "run=true" not in open(f"{t}/wf-out").read():
        sys.exit(f"FAIL: a gate step of release.yml did not pass with all names set: {r.stderr.strip()}")
if n < 2:
    sys.exit(f"FAIL: expected the bundle and apt gate steps in release.yml, found {n}")
# A pre-release tag must not change what apt "stable" serves (#1438): the apt job's if: skips a
# tag with a dash, as the winget job does.
m = re.search(r"^  apt:\n(?:    .*\n|\s*\n)*?    if: (.*)$", "\n".join(lines), re.M)
if not m or "!contains(github.ref_name, '-')" not in m.group(1) or "'push'" not in m.group(1):
    sys.exit("FAIL: the apt job of release.yml must skip a pre-release tag (if: ... !contains(github.ref_name, '-'))")
PY
echo "gate-test.sh: ok (all set runs, empty or unset skips, names only, bad names fail, release.yml calls intact, apt job skips pre-releases)"

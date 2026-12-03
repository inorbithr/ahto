#!/usr/bin/env bash
# spec-check.sh model-checks the TLA+ specs under atlas/specs with TLC (RFC 0036). Every
# <Spec>.cfg and <Spec>.<case>.cfg next to a <Spec>.tla is one run. A cfg whose first line
# is `\* expect: violated <Name>` states a known window: it passes only when TLC reports
# exactly that invariant violated. Every other cfg passes only when TLC finds no error.
#
#   scripts/spec-check.sh [-v] [name]     name: a spec (MembershipLog) or one cfg
#                                         (MembershipLog.file); -v prints TLC's output
#
# TLC comes from one pinned tla2tools.jar, checked against its SHA-256 and cached in the
# user's cache directory; it is never committed. It needs Java 11 or newer. Opt-in: no
# default gate runs it (docs/specs.md); .github/workflows/tla.yml runs it on a change to a
# spec or to src/p2p. SPEC_CHECK_TIMEOUT=<seconds> fails a cfg that runs longer (needs
# `timeout`, which the CI runner has).
set -euo pipefail

version=v1.7.4
sum=936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88
url=https://github.com/tlaplus/tlaplus/releases/download/$version/tla2tools.jar

verbose=0
if [[ ${1:-} == -v ]]; then verbose=1; shift; fi
want=${1:-}

root=$(cd "$(dirname "$0")/.." && pwd)
specs=$root/atlas/specs

if [[ -n ${SPEC_CHECK_TIMEOUT:-} ]]; then
  command -v timeout >/dev/null || { echo "SPEC_CHECK_TIMEOUT needs the timeout command on the PATH" >&2; exit 1; }
fi
command -v java >/dev/null || { echo "spec:check needs Java 11 or newer on the PATH (TLC runs on it)" >&2; exit 1; }

if [[ $(uname) == Darwin ]]; then cache=$HOME/Library/Caches/ahto/tla
else cache=${XDG_CACHE_HOME:-$HOME/.cache}/ahto/tla; fi
mkdir -p "$cache"

sha256() {
  if command -v sha256sum >/dev/null; then sha256sum "$1" | cut -d' ' -f1
  else shasum -a 256 "$1" | cut -d' ' -f1; fi
}

jar=$cache/tla2tools-$version.jar
if [[ ! -f $jar || $(sha256 "$jar") != "$sum" ]]; then
  echo "fetch tla2tools.jar $version"
  curl -fsSL --proto '=https' --retry 3 -o "$jar.part" "$url"
  got=$(sha256 "$jar.part")
  [[ $got == "$sum" ]] ||
    { echo "tla2tools.jar: SHA-256 is $got, want $sum" >&2; rm -f "$jar.part"; exit 1; }
  mv "$jar.part" "$jar"
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cp "$specs"/*.tla "$work"/

shopt -s nullglob
runs=0 failed=0
for cfg in "$specs"/*.cfg; do
  base=$(basename "$cfg" .cfg)
  spec=${base%%.*}
  [[ -z $want || $want == "$spec" || $want == "$base" ]] || continue
  [[ -f $specs/$spec.tla ]] || { echo "$base: no $spec.tla next to it" >&2; failed=$((failed + 1)); continue; }
  runs=$((runs + 1))

  expect=$(sed -n '1s/^\\\* expect: violated \([A-Za-z0-9_]*\).*$/\1/p' "$cfg")
  out=$work/$base.out
  start=$SECONDS
  code=0
  (cd "$work" && ${SPEC_CHECK_TIMEOUT:+timeout "$SPEC_CHECK_TIMEOUT"} java -XX:+UseParallelGC -cp "$jar" tlc2.TLC -workers 1 -metadir "$work/meta-$base" \
    -config "$cfg" "$spec.tla") >"$out" 2>&1 || code=$?
  secs=$((SECONDS - start))
  states=$(grep -E '^[0-9]+ states generated' "$out" | tail -1 | sed -E 's/^([0-9]+) states generated, ([0-9]+) distinct states found.*/\1 states, \2 distinct/' || true)
  violated=$(sed -n 's/^Error: Invariant \([A-Za-z0-9_]*\) is violated.*/\1/p' "$out" | head -1 || true)
  [[ -n $violated ]] || violated=$(sed -n 's/^Error: Action property \([A-Za-z0-9_]*\) is violated.*/\1/p' "$out" | head -1 || true)
  if grep -q '^Error: Temporal properties were violated' "$out"; then violated=${violated:-a temporal property}; fi

  if [[ -z $expect && $code -eq 0 ]] && grep -q '^Model checking completed. No error has been found.' "$out"; then
    printf '%-28s ok        %s, %ss\n' "$base" "$states" "$secs"
    ((verbose)) && cat "$out"
  elif [[ -n $expect && $violated == "$expect" ]]; then
    printf '%-28s window    %s violated as expected, %s, %ss\n' "$base" "$expect" "${states:-n/a}" "$secs"
    ((verbose)) && cat "$out"
  else
    if [[ $code -eq 124 && -n ${SPEC_CHECK_TIMEOUT:-} ]]; then
      printf '%-28s FAILED    timed out after %ss\n' "$base" "$SPEC_CHECK_TIMEOUT"
    elif [[ -n $expect ]]; then
      printf '%-28s FAILED    want %s violated, got %s (exit %s)\n' "$base" "$expect" "${violated:-no violation}" "$code"
    else
      printf '%-28s FAILED    %s (exit %s)\n' "$base" "${violated:+$violated violated}" "$code"
    fi
    cat "$out"
    failed=$((failed + 1))
  fi
done

if [[ $runs -eq 0 ]]; then echo "no spec named ${want:-anything} under atlas/specs" >&2; exit 1; fi
if [[ $failed -gt 0 ]]; then echo "$failed of $runs spec runs failed" >&2; exit 1; fi
echo "$runs spec runs passed"

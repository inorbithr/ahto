package check

import (
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

// A check is a Go build, vet, lint or test, and each of them uses every CPU on its own. In
// CI that is what the runner is for. On a developer machine, every CPU times one check per
// CPU took the load average past 300 on a 14-core Mac while other work ran (2026-12-04), so
// off CI a run shares the machine: fewer checks at once, each with a share of the CPUs,
// and on macOS at a lower priority (lowerPriority).

// DefaultJobs is the -j default of every command that runs checks or test commands.
func DefaultJobs() int { return defaultJobs(onCI(), runtime.NumCPU()) }

// ShareMachine makes the checks r starts share a developer machine when jobs run at once:
// each gets GOMAXPROCS of its share of the CPUs, and on macOS this process (and so every
// check) drops to a lower priority. In CI it does nothing.
func (r *Repo) ShareMachine(jobs int) {
	if onCI() {
		return
	}
	r.Procs = procsFor(runtime.NumCPU(), jobs)
	lowerPriority()
}

// onCI is whether this run is in CI. GitHub Actions and most CI systems set CI.
func onCI() bool { return os.Getenv("CI") != "" }

// maxLocalJobs is mise's own default of `jobs`. Off CI the cap must not allow more tasks at
// once than mise would without it: on 48 CPUs a quarter is 12, which the cap raised (#886).
const maxLocalJobs = 8

// defaultJobs is how many checks run at once when -j is not given: every CPU in CI, a
// quarter of them (at least one, at most maxLocalJobs) on a developer machine.
func defaultJobs(ci bool, cpus int) int {
	if ci {
		return cpus
	}
	return min(maxLocalJobs, max(1, cpus/4))
}

// procsFor is the GOMAXPROCS of each check on a developer machine: the CPUs split over the
// checks that run at once, at least two, so the checks together use about the CPUs there are.
func procsFor(cpus, jobs int) int {
	return max(2, cpus/max(1, jobs))
}

// withProcs adds GOMAXPROCS=procs to env unless procs is 0 or env already sets it (a
// GOMAXPROCS the caller chose wins).
func withProcs(env []string, procs int) []string {
	if procs <= 0 || slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "GOMAXPROCS=") }) {
		return env
	}
	return append(slices.Clip(env), "GOMAXPROCS="+strconv.Itoa(procs))
}

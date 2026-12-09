// Package confinetest is what tests about confinement share: a host that cannot confine skips
// them loudly, and a job that can confine says so (AHTO_REQUIRE_CONFINE=1) and then fails
// instead of skipping.
package confinetest

import (
	"os"
	"testing"
)

// Env names the variable the confinement CI job sets.
const Env = "AHTO_REQUIRE_CONFINE"

// Required is whether this run must be able to confine.
func Required() bool { return os.Getenv(Env) == "1" }

// SkipOrFail is for a test that found the host cannot confine (err says why). It fails when
// the run requires confinement, and skips with a loud reason otherwise.
func SkipOrFail(t testing.TB, err error) {
	t.Helper()
	if Required() {
		t.Fatalf("%s=1 but this host cannot confine: %v", Env, err)
	}
	t.Skipf("skipped: confinement is not available on this host (%v); it is proven in the confinement CI job (%s=1)", err, Env)
}

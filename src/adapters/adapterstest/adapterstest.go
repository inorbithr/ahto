// Package adapterstest holds the checks every adapter kind's tests share.
package adapterstest

import (
	"os"
	"sync"
	"testing"

	"github.com/inorbithr/ahto/src/adapters"
)

// Live skips a test that needs the compose stack unless AHTO_TEST_ADAPTERS is set.
func Live(t testing.TB) {
	t.Helper()
	if os.Getenv("AHTO_TEST_ADAPTERS") == "" {
		t.Skip("set AHTO_TEST_ADAPTERS=1 with the compose stack up (mise run test:adapters)")
	}
}

// Migrations runs a kind's migrations through one full cycle: every migration is
// pending, up applies them all, a second up applies nothing, down rolls them back
// one at a time to version 0, a further down does nothing, and up applies them all
// again. It returns how many migrations the kind has. Call Reset to leave nothing.
func Migrations(t testing.TB, m *adapters.Migrator) int {
	t.Helper()
	ctx := t.Context()
	if !m.Has() {
		t.Fatalf("%s has no migrations", m.Name())
	}
	st, err := m.Status(ctx)
	if err != nil || len(st) == 0 {
		t.Fatalf("status = %+v, %v", st, err)
	}
	for _, s := range st {
		if s.Applied {
			t.Fatalf("%s is applied before up", s.Name)
		}
	}
	up, err := m.Up(ctx)
	if err != nil || len(up) != len(st) || up[0].Direction != "up" {
		t.Fatalf("up = %+v, %v", up, err)
	}
	if st, err = m.Status(ctx); err != nil || !st[len(st)-1].Applied || st[len(st)-1].AppliedAt.IsZero() {
		t.Fatalf("status after up = %+v, %v", st, err)
	}
	if v, err := m.Version(ctx); err != nil || v != st[len(st)-1].Version {
		t.Fatalf("version after up = %d, %v", v, err)
	}
	if again, err := m.Up(ctx); err != nil || len(again) != 0 {
		t.Fatalf("second up = %+v, %v", again, err)
	}
	Reset(t, m, len(st))
	if again, err := m.Up(ctx); err != nil || len(again) != len(st) {
		t.Fatalf("up after down = %+v, %v", again, err)
	}
	return len(st)
}

// Reset rolls back n migrations one at a time, then checks nothing is left.
func Reset(t testing.TB, m *adapters.Migrator, n int) {
	t.Helper()
	ctx := t.Context()
	for range n {
		r, err := m.Down(ctx)
		if err != nil || r == nil || r.Direction != "down" {
			t.Fatalf("down = %+v, %v", r, err)
		}
	}
	if r, err := m.Down(ctx); err != nil || r != nil {
		t.Fatalf("down at version 0 = %+v, %v", r, err)
	}
	if v, err := m.Version(ctx); err != nil || v != 0 {
		t.Fatalf("version after down = %d, %v", v, err)
	}
}

// Concurrent runs up on two migrators at once, from version 0, and checks the n
// migrations were applied once between them.
func Concurrent(t testing.TB, n int, migrator func() (*adapters.Migrator, error)) {
	t.Helper()
	var wg sync.WaitGroup
	counts, errs := make([]int, 2), make([]error, 2)
	for i := range 2 {
		wg.Go(func() {
			m, err := migrator()
			if err == nil {
				var res []adapters.MigrationResult
				res, err = m.Up(t.Context())
				counts[i] = len(res)
			}
			errs[i] = err
		})
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil || counts[0]+counts[1] != n {
		t.Fatalf("concurrent up applied %v of %d, errors %v", counts, n, errs)
	}
}

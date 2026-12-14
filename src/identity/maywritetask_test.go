package identity

import (
	"context"
	"testing"

	"github.com/inorbithr/ahto/src/p2p"
)

// TestMayWriteTask: the check a run's task_id passes follows the task rule: a scoped
// tasks.write holds for the tasks of the repositories its glob matches and no others, a
// network-wide one and admin for every task, a reader for none (RFC 0056, RFC 0047 D3).
func TestMayWriteTask(t *testing.T) {
	f := newFixture(t)
	f.svc.Resolve = scopeCatalog().resolve
	repoOf := map[string]string{"in": "1", "out": "3", "none": ""}
	f.svc.TaskRepo = func(id string) (string, bool) { r, ok := repoOf[id]; return r, ok }
	as := func(id string, roles p2p.RoleSet, glob string) context.Context {
		return incoming(sessionID(t, f.session(t, f.person(t, id, roles, glob))))
	}
	scoped, whole := as("p1", RoleTasksWrite, "github.com/acme/*"), as("p2", RoleTasksWrite, "")
	admin, reader := as("p3", RoleAdmin, ""), as("p4", RoleMember, "")
	for _, c := range []struct {
		name string
		ctx  context.Context
		id   string
		want bool
	}{
		{"scoped, task in scope", scoped, "in", true},
		{"scoped, task in another repository", scoped, "out", false},
		{"scoped, task with no repository", scoped, "none", false},
		{"scoped, unknown task", scoped, "nope", false},
		{"network-wide", whole, "out", true},
		{"admin", admin, "out", true},
		{"reader", reader, "in", false},
		{"no session", incoming(""), "in", false},
	} {
		if got := f.svc.MayWriteTask(c.ctx, c.id); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

package task

import (
	"fmt"
	"slices"
	"testing"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
)

// A task is about its own repository, its issue's and those of every task above it, removed ones
// and a loop of parents included.
func TestRepositoriesOfParents(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	about := func(repo string) func(*taskv1.AddTaskRequest) {
		return func(r *taskv1.AddTaskRequest) { r.RepositoryId = repo }
	}
	issue := func(r *taskv1.AddTaskRequest) {
		r.Issue = &taskv1.IssueRef{Kind: "github_issue", Repo: "github.com/acme/tracker", Number: 1}
	}
	root := add(t, st, "", "project", about("github.com/acme/widget")).GetId()
	mid := add(t, st, root, "step", issue).GetId()
	leaf := add(t, st, mid, "part").GetId()
	own := add(t, st, mid, "part two", about("github.com/acme/gadget")).GetId()
	other := add(t, st, "", "another project", about("github.com/acme/other")).GetId()
	bare := add(t, st, "", "no repository").GetId()
	check := func(when, id string, want ...string) {
		t.Helper()
		got, err := st.repositoriesOf(id)
		if err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s: repositories %q, want %q", when, got, want)
		}
	}
	check("root", root, "github.com/acme/widget")
	check("child with an issue", mid, "github.com/acme/tracker", "github.com/acme/widget")
	check("grandchild", leaf, "github.com/acme/tracker", "github.com/acme/widget")
	check("grandchild with its own", own, "github.com/acme/gadget", "github.com/acme/tracker", "github.com/acme/widget")
	check("another project", other, "github.com/acme/other")
	check("no repository", bare)
	check("unknown task", "01UNKNOWN")
	set := func(sql string, args ...any) {
		t.Helper()
		if _, err := st.db.ExecContext(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.RemoveTask(t.Context(), &taskv1.RemoveTaskRequest{Id: root}); err != nil {
		t.Fatal(err)
	}
	check("removed project", leaf, "github.com/acme/tracker", "github.com/acme/widget")
	set("UPDATE tasks SET parent_id = ? WHERE id = ?", leaf, root)
	check("loop of parents", leaf, "github.com/acme/tracker", "github.com/acme/widget")
	set("ALTER TABLE tasks RENAME COLUMN repository_id TO gone")
	if r, err := st.repositoriesOf(leaf); err == nil {
		t.Errorf("a store that cannot be read answered %q without an error", r)
	}
}

// BenchmarkRepositoriesOf is what one distinct task costs a gateway with a never_share list.
func BenchmarkRepositoriesOf(b *testing.B) {
	st := openStore(b)
	root := add(b, st, "", "project", func(r *taskv1.AddTaskRequest) { r.RepositoryId = "github.com/acme/widget" })
	if _, err := st.db.ExecContext(b.Context(), `INSERT INTO tasks BY NAME
		SELECT t.* REPLACE ('bench' || n.i AS id) FROM tasks t, range(20000) n(i)`); err != nil {
		b.Fatal(err)
	}
	id := root.GetId()
	b.Run("get", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := st.get(b.Context(), id); err != nil {
				b.Fatal(err)
			}
		}
	})
	for _, depth := range []int{0, 1, 4, 8} {
		for ; depth > 0 && depth != depthOf(b, st, id); id = add(b, st, id, "step").GetId() {
		}
		b.Run(fmt.Sprintf("depth=%d", depth), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if r, err := st.repositoriesOf(id); err != nil || (depth == 0 && len(r) != 1) {
					b.Fatal(r, err)
				}
			}
		})
	}
}

func depthOf(b *testing.B, st *Store, id string) int {
	r, err := st.GetTask(b.Context(), &taskv1.GetTaskRequest{Id: id})
	if err != nil {
		b.Fatal(err)
	}
	return len(r.GetPath())
}

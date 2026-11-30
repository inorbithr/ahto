package runs

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

// rowsOf reads every row of a view.
func rowsOf(t testing.TB, st *Store, view string) [][]any {
	t.Helper()
	seq, err := st.Rows(t.Context(), view)
	if err != nil {
		t.Fatal(err)
	}
	var out [][]any
	for row, err := range seq {
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, row)
	}
	return out
}

// A run's provider and repository, and its patch summary, land in the store and read
// back through the views, a running run too.
func TestPatchWritePathAndViews(t *testing.T) {
	st, _ := openStore(t)
	r := must[Run](t)(st.Create(t.Context(), New{Agent: "claude", BaseCommit: "abc", Provider: "firecracker", Repo: "https://example.com/r.git"}))
	if r.Provider != "firecracker" || r.Repo != "https://example.com/r.git" {
		t.Fatalf("row %+v", r)
	}
	must[Run](t)(st.Assign(t.Context(), r.ID, "peer-1", time.Minute))
	must[Run](t)(st.Start(t.Context(), r.ID, "peer-1", time.Minute))

	changes := rowsOf(t, st, "run_changes")
	if len(changes) != 1 || changes[0][1] != "running" || changes[0][6] != "abc" {
		t.Fatalf("run_changes before the patch: %v", changes)
	}
	if files := changes[0][8]; !reflect.DeepEqual(files, []any{}) {
		t.Errorf("files before the patch %#v, want empty", files)
	}

	e := must[Event](t)(st.AddPatch(t.Context(), r.ID, "patch: 2 files", Patch{
		Files: []string{"a.go", "b.go"}, Commands: []string{"go test ./..."}, Hosts: []string{"api.example.com"},
		BaseCommit: "abc", DiffSHA256: "d1ff",
	}))
	if e.Kind != KindPatch || e.Seq != 4 {
		t.Errorf("patch event %+v", e)
	}
	must[Run](t)(st.Finish(t.Context(), r.ID, "peer-1", 0))

	changes = rowsOf(t, st, "run_changes")
	if len(changes) != 1 {
		t.Fatalf("run_changes %v", changes)
	}
	c := changes[0]
	got := strings.TrimSpace(fmt.Sprintln(c[0] == r.ID, c[1], c[2], c[3], c[4], c[5], c[6], c[7], c[8], c[9], c[10]))
	want := "true finished peer-1 firecracker claude https://example.com/r.git abc d1ff [a.go b.go] [go test ./...] [api.example.com]"
	if got != want {
		t.Errorf("run_changes row\n got %s\nwant %s", got, want)
	}
	if c[16] == nil || c[15] == nil {
		t.Errorf("started_at %v, ended_at %v; want both set", c[15], c[16])
	}
	if n := len(rowsOf(t, st, "run_events")); n != 5 {
		t.Errorf("%d events, want 5", n)
	}
	if runs := rowsOf(t, st, "runs"); len(runs) != 1 || runs[0][4] != "firecracker" {
		t.Errorf("runs view %v", runs)
	}
}

// Every text of a patch and of a run's row is cleaned like an event's: secrets masked,
// URL logins dropped, control characters gone, and each list cut at MaxListed.
func TestPatchIsCleaned(t *testing.T) {
	st, _ := openStore(t)
	key := "ghp_" + strings.Repeat("A1b2C3d4E5", 4)[:36]
	r := must[Run](t)(st.Create(t.Context(), New{Agent: "claude", Repo: "https://user:" + key + "@example.com/r.git"}))
	files := make([]string, MaxListed+5)
	for i := range files {
		files[i] = fmt.Sprintf("f%d.go", i)
	}
	files[0] = "evil\x1b[31m.go"
	must[Event](t)(st.AddPatch(t.Context(), r.ID, "export TOKEN="+key, Patch{
		Files: files, Commands: []string{"curl -H 'Authorization: token " + key + "' https://example.com"},
		Hosts: []string{"https://u:" + key + "@example.com"},
	}))
	var all strings.Builder
	for _, v := range []string{"runs", "run_events", "run_changes"} {
		fmt.Fprint(&all, rowsOf(t, st, v))
	}
	if strings.Contains(all.String(), key) || strings.Contains(all.String(), "\x1b") {
		t.Fatalf("a secret or an escape reached the store: %s", all.String())
	}
	c := rowsOf(t, st, "run_changes")[0]
	if n := len(c[8].([]any)); n != MaxListed || c[13] != true {
		t.Errorf("%d files, lists_cut %v; want %d and true", n, c[13], MaxListed)
	}
	if f := c[8].([]any)[0]; f != "evil[31m.go" {
		t.Errorf("first file %q", f)
	}
}

// Prune deletes a run's patch with its events and its row.
func TestPrunePatches(t *testing.T) {
	st, c := openStore(t)
	r := runIn(t, st, Running)
	must[Event](t)(st.AddPatch(t.Context(), r.ID, "patch", Patch{Files: []string{"a"}}))
	must[Run](t)(st.Finish(t.Context(), r.ID, r.Peer, 0))
	c.Add(time.Hour)
	if n := must[int64](t)(st.Prune(t.Context(), c.Now())); n != 1 {
		t.Fatalf("pruned %d", n)
	}
	var left int
	if err := st.db.QueryRowContext(t.Context(), `SELECT count(*) FROM run_patches`).Scan(&left); err != nil || left != 0 {
		t.Errorf("%d patches left (%v)", left, err)
	}
}

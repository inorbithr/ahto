package function

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
)

// perRepo answers one row a letter of the repository's name, with a note that is null on
// every odd row of repository "bb" only, so the merge must expand the nulls of the
// others.
func perRepo() Builtin {
	return Builtin{
		Name: "per_repo", Title: "Per repository", Description: "rows per repository for tests", Category: CategoryQuality,
		Columns: []Col{{Name: "letter", Type: Text}, {Name: "note", Type: Text}},
		Pure:    true,
		Run: func(_ context.Context, call BuiltinCall) (array.RecordReader, error) {
			schema := arrow.NewSchema([]arrow.Field{{Name: "letter", Type: arrow.BinaryTypes.String}, {Name: "note", Type: arrow.BinaryTypes.String, Nullable: true}}, nil)
			b := array.NewRecordBuilder(memory.DefaultAllocator, schema)
			defer b.Release()
			for i, r := range call.Repository {
				b.Field(0).(*array.StringBuilder).Append(string(r))
				if call.Repository == "bb" && i%2 == 1 {
					b.Field(1).AppendNull()
				} else {
					b.Field(1).(*array.StringBuilder).Append("n")
				}
			}
			rec := b.NewRecordBatch()
			defer rec.Release()
			return array.NewRecordReader(schema, []arrow.RecordBatch{rec})
		},
	}
}

// TestCallAcross runs one built-in over several repositories in one Call: one table, the
// repository first, in the order asked, each run resolved, cached and kept on its own.
func TestCallAcross(t *testing.T) {
	ctx := context.Background()
	head := strings.Repeat("cd", 20)
	none := perRepo()
	none.Name, none.NoRepository = "no_repo", true
	s, err := NewServer(ServerOptions{
		Dir: t.TempDir(), Builtins: []Builtin{perRepo(), none, words()},
		Resolve: func(_ context.Context, repo, commit string) (string, string, error) {
			if repo == "missing" {
				return "", "", status.Error(codes.NotFound, "no repository missing")
			}
			if commit != "HEAD" {
				t.Errorf("%s was not called at its head: %q", repo, commit)
			}
			return repo, head, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close(ctx) })

	call := func(repos ...string) (*functionv1.CallResponse, error) {
		return s.Call(ctx, &functionv1.CallRequest{Name: "per_repo", Repositories: repos})
	}
	out, err := call("ccc", " bb", "a", "ccc", "")
	if err != nil {
		t.Fatal(err)
	}
	rows := out.GetRows()
	var names []string
	for _, c := range rows.GetColumns() {
		names = append(names, c.GetName())
	}
	if !slices.Equal(names, []string{"repository", "letter", "note"}) {
		t.Fatalf("columns = %v", names)
	}
	repo, letter, note := rows.GetColumns()[0], rows.GetColumns()[1], rows.GetColumns()[2]
	// Order as given, the duplicate and the blank dropped, the space trimmed.
	if want := []string{"ccc", "ccc", "ccc", "bb", "bb", "a"}; rows.GetRows() != 6 || !slices.Equal(repo.GetStrings(), want) {
		t.Fatalf("repository = %v (%d rows), want %v", repo.GetStrings(), rows.GetRows(), want)
	}
	if want := []string{"c", "c", "c", "b", "b", "a"}; !slices.Equal(letter.GetStrings(), want) {
		t.Errorf("letter = %v, want %v", letter.GetStrings(), want)
	}
	if want := []bool{false, false, false, false, true, false}; !slices.Equal(note.GetNulls(), want) || len(letter.GetNulls()) != 0 {
		t.Errorf("nulls = %v / %v, want %v and none", note.GetNulls(), letter.GetNulls(), want)
	}
	if out.GetCached() || out.GetRun().GetRowsOut() != 6 {
		t.Errorf("first call: cached %v, run %v", out.GetCached(), out.GetRun())
	}
	// Each repository's run is kept, the sum is not.
	runs, err := s.ListRuns(ctx, &functionv1.ListRunsRequest{Name: "per_repo"})
	if err != nil || len(runs.GetRuns()) != 3 {
		t.Fatalf("runs = %d %v, want 3", len(runs.GetRuns()), err)
	}
	if again, err := call("a", "bb"); err != nil || !again.GetCached() || again.GetRows().GetRows() != 3 {
		t.Errorf("again: %v %v, want cached and 3 rows", again, err)
	}

	many := make([]string, MaxRepositories+1)
	for i := range many {
		many[i] = strings.Repeat("r", i+1)
	}
	for _, c := range []struct {
		name string
		req  *functionv1.CallRequest
		want codes.Code
		says string
	}{
		{"also a repository", &functionv1.CallRequest{Name: "per_repo", Repository: "a", Repositories: []string{"bb"}}, codes.InvalidArgument, "not both"},
		{"also a commit", &functionv1.CallRequest{Name: "per_repo", CommitOid: head, Repositories: []string{"bb"}}, codes.InvalidArgument, "not both"},
		{"only blanks", &functionv1.CallRequest{Name: "per_repo", Repositories: []string{" ", ""}}, codes.InvalidArgument, "names no repository"},
		{"too many", &functionv1.CallRequest{Name: "per_repo", Repositories: many}, codes.InvalidArgument, "at most 50"},
		{"no repository read", &functionv1.CallRequest{Name: "no_repo", Repositories: []string{"a"}}, codes.InvalidArgument, "nothing to compare"},
		{"one is missing", &functionv1.CallRequest{Name: "per_repo", Repositories: []string{"a", "missing"}}, codes.NotFound, "missing: no repository missing"},
		{"bad arg", &functionv1.CallRequest{Name: "words", Repositories: []string{"a"}, Args: map[string]string{"n": "0"}}, codes.InvalidArgument, "a: "},
	} {
		if _, err := s.Call(ctx, c.req); code(err) != c.want || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want %s saying %q", c.name, err, c.want, c.says)
		}
	}
}

// TestMergeAcrossCut cuts the merged answer at the limit, partway through a repository,
// and keeps the nulls in step with the rows.
func TestMergeAcrossCut(t *testing.T) {
	col := func(vals []string, nulls []bool) *functionv1.CallResponse {
		return &functionv1.CallResponse{Rows: &functionv1.Batch{Rows: int64(len(vals)), Columns: []*functionv1.Column{{Name: "v", Type: Text, Strings: vals, Nulls: nulls}}}}
	}
	empty := &functionv1.CallResponse{Rows: &functionv1.Batch{Columns: []*functionv1.Column{{Name: "v", Type: Text}}}}
	b, cut, err := mergeAcross([]string{"e", "x", "y", "z"}, []*functionv1.CallResponse{
		empty, col([]string{"1", "2"}, nil), col([]string{"3", "", "5"}, []bool{false, true, false}), col([]string{"6"}, nil),
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	if !cut || b.GetRows() != 4 {
		t.Fatalf("rows %d cut %v, want 4 and cut", b.GetRows(), cut)
	}
	if got := b.GetColumns()[0].GetStrings(); !slices.Equal(got, []string{"x", "x", "y", "y"}) {
		t.Errorf("repository = %v", got)
	}
	if got := b.GetColumns()[1].GetNulls(); !slices.Equal(got, []bool{false, false, false, true}) {
		t.Errorf("nulls = %v", got)
	}
	// Answers that do not have the same columns, or that name repository, are refused.
	if _, _, err := mergeAcross([]string{"x", "y"}, []*functionv1.CallResponse{col([]string{"1"}, nil), empty, {Rows: &functionv1.Batch{}}}[:2], 9); err != nil {
		t.Errorf("an empty answer with the same columns: %v", err)
	}
	if _, _, err := mergeAcross([]string{"x", "y"}, []*functionv1.CallResponse{col([]string{"1"}, nil), {Rows: &functionv1.Batch{Rows: 1, Columns: []*functionv1.Column{{Name: "w", Type: Text, Strings: []string{"2"}}}}}}, 9); err == nil {
		t.Error("another column name is merged")
	}
	if _, _, err := mergeAcross([]string{"x"}, []*functionv1.CallResponse{{Rows: &functionv1.Batch{Columns: []*functionv1.Column{{Name: "repository", Type: Text}}}}}, 9); err == nil {
		t.Error("a repository column of its own is merged")
	}
}

// A commit with no repository is resolved to the repository that holds it, so an agent
// that has only a commit id still calls; with no resolver it is an invalid argument.
func TestResolveCommitWithoutRepository(t *testing.T) {
	ctx := context.Background()
	s := &Server{}
	if _, _, err := s.resolve(ctx, "", "abc1234"); status.Code(err) != codes.InvalidArgument {
		t.Errorf("no resolver: %v, want InvalidArgument", err)
	}
	var gotRepo string
	s.opts.Resolve = func(_ context.Context, repo, commit string) (string, string, error) {
		gotRepo = repo
		if commit == "nope" {
			return "", "", errors.New("no commit nope")
		}
		return "repo-1", strings.Repeat("ab", 20), nil
	}
	id, full, err := s.resolve(ctx, "", "abc1234")
	if err != nil || id != "repo-1" || len(full) != 40 || gotRepo != "" {
		t.Errorf("resolve(, abc1234) = %q, %q, %v (resolver got repo %q)", id, full, err, gotRepo)
	}
	if _, _, err := s.resolve(ctx, "", "nope"); status.Code(err) != codes.NotFound {
		t.Errorf("unknown commit: %v, want NotFound", err)
	}
	if id, full, err := s.resolve(ctx, "", ""); err != nil || id != "" || full != "" {
		t.Errorf("no repository and no commit: %q %q %v, want none", id, full, err)
	}
}

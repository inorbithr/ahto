package identity

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/apache/arrow-go/v18/arrow/array"
	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/protocol/transcode"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"
)

// filterAnswer runs the never_share filter of one call over out, as the gateway does. An error
// is a refused answer: nothing of out reaches the caller.
func filterAnswer(t *testing.T, f *fixture, c *protocol.Caller, rpc *transcode.Rpc, out proto.Message) error {
	t.Helper()
	if edit := f.svc.Redact(c, rpc); edit != nil {
		return edit(out)
	}
	return nil
}

func readRPC(t *testing.T, backend string, md protoreflect.MethodDescriptor) *transcode.Rpc {
	t.Helper()
	r := rpcOf(t, backend, md)
	r.Bindings = []transcode.Binding{{Verb: http.MethodGet}}
	return r
}

func answerText(t *testing.T, m proto.Message) string {
	t.Helper()
	b, err := protojson.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The never_share filter covers a single record as it covers a list: a run on a barred repository
// is in neither ListRuns nor GetRun, and a run on another repository is in both.
func TestNeverShareFiltersOneRun(t *testing.T) {
	f, _, admin, _, visitor := neverFixture(t)
	f.svc.Public = true
	const text = "words: the run failed here"
	fs, err := function.NewServer(function.ServerOptions{Dir: t.TempDir(), CompileDir: t.TempDir(), Builtins: []function.Builtin{{
		Name: "words", Title: "Words", Description: "Fails.", Category: function.CategoryQuality,
		Columns: []function.Col{{Name: "word", Type: function.Text}},
		Run: func(context.Context, function.BuiltinCall) (array.RecordReader, error) {
			return nil, errors.New(text)
		},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close(context.Background()) })
	fs.SetPublic(true)
	ctx := t.Context()
	for _, repo := range []string{"3", "1"} { // run 1 is on the barred repository, run 2 is not
		if _, err := fs.Call(ctx, &functionv1.CallRequest{Name: "words", Repository: repo}); err == nil {
			t.Fatalf("the run on repository %s did not fail", repo)
		}
	}
	fm := functionv1.File_ahto_function_v1_service_proto.Services().ByName("FunctionService").Methods()
	list, get := readRPC(t, "function", fm.ByName("ListRuns")), readRPC(t, "function", fm.ByName("GetRun"))
	for who, c := range map[string]*protocol.Caller{"visitor": visitor, "admin": admin} {
		t.Run(who, func(t *testing.T) {
			lreq := &functionv1.ListRunsRequest{Name: "words"}
			if _, err := f.svc.Authorize(c, list, lreq); err != nil {
				t.Fatalf("ListRuns: %v", err)
			}
			runs, err := fs.ListRuns(ctx, lreq)
			if err != nil {
				t.Fatal(err)
			}
			if n := len(runs.GetRuns()); n != 2 {
				t.Fatalf("%d runs recorded, want 2", n)
			}
			if err := filterAnswer(t, f, c, list, runs); err != nil {
				t.Fatalf("ListRuns filter: %v", err)
			}
			if r := runs.GetRuns(); len(r) != 1 || r[0].GetRepository() != "1" {
				t.Errorf("ListRuns after the filter: %v, want the run on repository 1 only", r)
			}
			one := func(id string) (*functionv1.GetRunResponse, error) {
				req := &functionv1.GetRunRequest{Name: "words", Id: id}
				if _, err := f.svc.Authorize(c, get, req); err != nil {
					return nil, err
				}
				out, err := fs.GetRun(ctx, req)
				if err != nil {
					t.Fatalf("GetRun %s: %v", id, err)
				}
				return out, filterAnswer(t, f, c, get, out)
			}
			if out, err := one("1"); err == nil && (out.GetRun().GetRepository() != "" || strings.Contains(answerText(t, out), text)) {
				t.Errorf("GetRun answers the run on a barred repository")
			}
			if out, err := one("2"); err != nil || out.GetRun().GetRepository() != "1" {
				t.Errorf("GetRun of a run on another repository: %v, %v", out, err)
			}
		})
	}
}

// A crash whose top frame is in a barred repository keeps nothing of it: not the frame, and not
// the raw text that names it.
func TestNeverShareFiltersOneCrash(t *testing.T) {
	f, _, admin, _, _ := neverFixture(t)
	dm := debugv1.File_ahto_debug_v1_debug_proto.Services().ByName("DebugService").Methods()
	frame := func() *debugv1.Frame {
		return &debugv1.Frame{Function: "barredfn", File: "barred.go", Code: &debugv1.CodeRef{Repository: "3", Path: "barred.go"}}
	}
	for name, out := range map[string]proto.Message{
		"ListCrashes": &debugv1.ListCrashesResponse{Crashes: []*debugv1.CrashSummary{{Id: "x", Top: frame()}}},
		"GetCrash": &debugv1.GetCrashResponse{Summary: &debugv1.CrashSummary{Id: "x", Top: frame()},
			Crashing: &debugv1.Goroutine{Frames: []*debugv1.Frame{frame()}}, Raw: "barredfn at barred.go:7"},
	} {
		if err := filterAnswer(t, f, admin, readRPC(t, "debug", dm.ByName(protoreflect.Name(name))), out); err != nil {
			continue
		}
		if s := answerText(t, out); strings.Contains(s, "barred") {
			t.Errorf("%s after the filter: %s", name, s)
		}
	}
}

// repoPaths are the ways from an answer to each field that names a repository, to a depth of
// eight messages; a message inside itself is not followed.
func repoPaths(d protoreflect.MessageDescriptor, depth int, seen map[protoreflect.FullName]bool) [][]protoreflect.FieldDescriptor {
	if seen[d.FullName()] || depth > 7 {
		return nil
	}
	seen[d.FullName()] = true
	defer delete(seen, d.FullName())
	var out [][]protoreflect.FieldDescriptor
	names := repoFields(d)
	if fd := d.Fields().ByName("identity_key"); fd != nil && fd.Kind() == protoreflect.StringKind {
		names = append(names, fd)
	}
	for _, fd := range names {
		out = append(out, []protoreflect.FieldDescriptor{fd})
	}
	fs := d.Fields()
	for i := range fs.Len() {
		fd := fs.Get(i)
		if fd.IsMap() || fd.Kind() != protoreflect.MessageKind {
			continue
		}
		for _, p := range repoPaths(fd.Message(), depth+1, seen) {
			out = append(out, append([]protoreflect.FieldDescriptor{fd}, p...))
		}
	}
	return out
}

// setPath puts one name at the end of a path, with one element in each list on the way.
func setPath(m protoreflect.Message, p []protoreflect.FieldDescriptor, name string) {
	fd := p[0]
	switch {
	case len(p) == 1 && fd.IsList():
		m.Mutable(fd).List().Append(protoreflect.ValueOfString(name))
	case len(p) == 1:
		m.Set(fd, protoreflect.ValueOfString(name))
	case fd.IsList():
		setPath(m.Mutable(fd).List().AppendMutable().Message(), p[1:], name)
	default:
		setPath(m.Mutable(fd).Message(), p[1:], name)
	}
}

// Every method of every service: wherever an answer can name a repository, the filter takes a
// barred one out or refuses the answer, and leaves another one alone.
func TestNeverShareFiltersEveryAnswer(t *testing.T) {
	const barred, open = "github.com/other/secret", "github.com/acme/x"
	for _, who := range []string{"admin", "visitor"} {
		t.Run(who, func(t *testing.T) {
			f, _, c, _, visitor := neverFixture(t)
			if who == "visitor" {
				f.svc.Public = true
				c = visitor
			}
			var kept, lost []string
			served, positions := 0, 0
			protoregistry.GlobalFiles.RangeFiles(func(fl protoreflect.FileDescriptor) bool {
				if !strings.HasPrefix(string(fl.Package()), "ahto.") {
					return true
				}
				for i := range fl.Services().Len() {
					ms := fl.Services().Get(i).Methods()
					for j := range ms.Len() {
						md := ms.Get(j)
						rpc := &transcode.Rpc{Method: md, Bindings: []transcode.Binding{{Verb: http.MethodGet}}}
						if _, err := f.svc.Authorize(c, rpc, dynamicpb.NewMessage(md.Input())); err != nil {
							continue
						}
						if f.svc.Redact(c, rpc) == nil {
							continue
						}
						served++
						for _, p := range repoPaths(md.Output(), 0, map[protoreflect.FullName]bool{}) {
							positions++
							at := string(md.FullName())
							for _, fd := range p {
								at += " " + string(fd.Name())
							}
							answer := func(name string) (string, error) {
								out := dynamicpb.NewMessage(md.Output())
								setPath(out, p, name)
								err := filterAnswer(t, f, c, rpc, out)
								return answerText(t, out), err
							}
							if s, err := answer(barred); err == nil && strings.Contains(s, barred) {
								kept = append(kept, at)
							}
							if s, err := answer(open); err != nil || !strings.Contains(s, open) {
								lost = append(lost, at)
							}
						}
					}
				}
				return true
			})
			sort.Strings(kept)
			sort.Strings(lost)
			t.Logf("%d methods answered, %d places that name a repository", served, positions)
			if len(kept) > 0 {
				t.Errorf("%d places keep a barred repository:\n%s", len(kept), strings.Join(kept, "\n"))
			}
			if len(lost) > 0 {
				t.Errorf("%d places lose a repository that is not barred:\n%s", len(lost), strings.Join(lost, "\n"))
			}
			if positions == 0 {
				t.Error("no place was checked")
			}
		})
	}
}

// A write has happened when its answer comes back, so an answer about a barred repository is
// emptied and not refused: the caller learns that the call worked and nothing about the record.
func TestNeverShareEmptiesTheAnswerOfAWrite(t *testing.T) {
	f, _, admin, _, _ := neverFixture(t)
	rpc := rpcOf(t, "task", taskv1.File_ahto_task_v1_task_proto.Services().ByName("TaskService").Methods().ByName("UpdateTask"))
	rpc.Bindings = []transcode.Binding{{Verb: http.MethodPatch}}
	for name, task := range map[string]*taskv1.Task{
		"its repository":  {Id: "t9", Title: "hidden", RepositoryId: "3"},
		"its issue":       {Id: "t9", Title: "hidden", Issue: &taskv1.IssueRef{Repo: "github.com/other/secret", Number: 7}},
		"its pull number": {Id: "t9", Title: "hidden", RepositoryId: "github.com/other/secret", Pr: "7"},
	} {
		out := &taskv1.UpdateTaskResponse{Task: task}
		if err := filterAnswer(t, f, admin, rpc, out); err != nil {
			t.Errorf("%s: a write that has happened reads as failed: %v", name, err)
		}
		if !proto.Equal(out, &taskv1.UpdateTaskResponse{}) {
			t.Errorf("%s: the answer keeps %s", name, answerText(t, out))
		}
	}
	out := &taskv1.UpdateTaskResponse{Task: &taskv1.Task{Id: "t1", Title: "open", RepositoryId: "1", Issue: &taskv1.IssueRef{Repo: "github.com/acme/x", Number: 7}}}
	want := proto.Clone(out)
	if err := filterAnswer(t, f, admin, rpc, out); err != nil || !proto.Equal(out, want) {
		t.Errorf("a task of another repository: %v, %s", err, answerText(t, out))
	}
}

// One frame of a barred repository, in any goroutine and at any depth, refuses the whole crash:
// its panic, its messages and its raw text say what the frame says. A crash without one is
// answered as it is.
func TestNeverShareReadsEveryFrameOfACrash(t *testing.T) {
	f, _, admin, _, _ := neverFixture(t)
	get := readRPC(t, "debug", debugv1.File_ahto_debug_v1_debug_proto.Services().ByName("DebugService").Methods().ByName("GetCrash"))
	frames := func(repos ...string) (out []*debugv1.Frame) {
		for _, r := range repos {
			out = append(out, &debugv1.Frame{Function: "fn" + r, Code: &debugv1.CodeRef{Repository: r}})
		}
		return out
	}
	crash := func(top string, crashing, group []string) *debugv1.GetCrashResponse {
		return &debugv1.GetCrashResponse{
			Summary:  &debugv1.CrashSummary{Id: "x", Panic: "text", Top: frames(top)[0]},
			Crashing: &debugv1.Goroutine{Frames: frames(crashing...)},
			Groups:   []*debugv1.GoroutineGroup{{Frames: frames("1")}, {Frames: frames(group...)}},
			Raw:      "text",
		}
	}
	for name, tc := range map[string]struct {
		out     *debugv1.GetCrashResponse
		refused bool
	}{
		"none":                     {crash("1", []string{"1", "2"}, []string{"2", "1"}), false},
		"the top frame":            {crash("3", []string{"1"}, []string{"1"}), true},
		"a deeper frame":           {crash("1", []string{"1", "2", "3"}, []string{"1"}), true},
		"a frame of another group": {crash("1", []string{"1"}, []string{"2", "3"}), true},
	} {
		want := proto.Clone(tc.out)
		err := filterAnswer(t, f, admin, get, tc.out)
		if tc.refused != (status.Code(err) == codes.NotFound) {
			t.Errorf("%s: %v", name, err)
		}
		if !tc.refused && !proto.Equal(tc.out, want) {
			t.Errorf("%s: the answer lost something: %s", name, answerText(t, tc.out))
		}
	}
}

// The filter does not look into map fields, so no answer may name a repository in one.
func TestNoAnswerNamesARepositoryInAMap(t *testing.T) {
	seen := map[protoreflect.FullName]bool{}
	var walk func(protoreflect.MessageDescriptor)
	walk = func(d protoreflect.MessageDescriptor) {
		if seen[d.FullName()] {
			return
		}
		seen[d.FullName()] = true
		for i := range d.Fields().Len() {
			fd := d.Fields().Get(i)
			switch {
			case fd.IsMap():
				if v := fd.MapValue().Message(); v != nil && namesRepo(v, map[protoreflect.FullName]bool{}) {
					t.Errorf("%s names a repository in a map: make it a list, or teach scrub maps", fd.FullName())
				}
			case fd.Message() != nil:
				walk(fd.Message())
			}
		}
	}
	protoregistry.GlobalFiles.RangeFiles(func(fl protoreflect.FileDescriptor) bool {
		for i := range fl.Services().Len() {
			for ms, j := fl.Services().Get(i).Methods(), 0; j < ms.Len(); j++ {
				if strings.HasPrefix(string(fl.Package()), "ahto.") {
					walk(ms.Get(j).Output())
				}
			}
		}
		return true
	})
	if len(seen) == 0 {
		t.Error("no answer was checked")
	}
}

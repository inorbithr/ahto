package protocol

import (
	"bytes"
	"os"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/protocol/record"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

func catalogRpc(t *testing.T, method string) *transcode.Rpc {
	t.Helper()
	for _, rpc := range CatalogRpcs() {
		if rpc.FullMethod() == method {
			return rpc
		}
	}
	t.Fatalf("no rpc %s", method)
	return nil
}

// roleCalls are the keyed calls of a role with an answer as the task service gives it.
func roleCalls() map[string][2]proto.Message {
	e := &taskv1.RoleEntry{Kind: "note", Key: "n-1", Text: "words of the role"}
	r := &taskv1.Role{Entries: []*taskv1.RoleEntry{e}}
	return map[string][2]proto.Message{
		"/ahto.task.v1.TaskService/NoteRole":     {&taskv1.NoteRoleRequest{Name: "lead"}, &taskv1.NoteRoleResponse{Entry: e}},
		"/ahto.task.v1.TaskService/ClaimRole":    {&taskv1.ClaimRoleRequest{Name: "lead"}, &taskv1.ClaimRoleResponse{Role: r}},
		"/ahto.task.v1.TaskService/ReleaseRole":  {&taskv1.ReleaseRoleRequest{Name: "lead"}, &taskv1.ReleaseRoleResponse{Role: r}},
		"/ahto.task.v1.TaskService/TakeOverRole": {&taskv1.TakeOverRoleRequest{Reason: "r"}, &taskv1.TakeOverRoleResponse{Role: r}},
	}
}

// The request record keeps the key of a role's call and not its answer: a repeat is refused as
// applied, so nothing is written twice, and the file never has the words.
func TestRecordKeepsNoAnswerOfARole(t *testing.T) {
	for _, kind := range tables {
		t.Run(kind, func(t *testing.T) {
			path := recordPath(t)
			o := Options{}
			if kind == "duck" {
				o.Records = stored(t, path)
			}
			g, _ := serveWith(t, Settings{}, o)
			for method, m := range roleCalls() {
				rpc := catalogRpc(t, method)
				claim := func() (*idemClaim, proto.Message, error) {
					return g.claim(t.Context(), &visit{client: "c", key: method}, SurfaceREST, "", "", rpc, m[0])
				}
				c, _, err := claim()
				if c == nil || err != nil {
					t.Fatalf("%s: %v %v", method, c, err)
				}
				c.finish(m[1])
				if c, out, err := claim(); c != nil || out != nil || reasonOf(err) != ReasonAnswerExpired {
					t.Errorf("%s again: %v %v %v, want %s", method, c, out, err, ReasonAnswerExpired)
				}
			}
			if st, err := g.RecordStats(t.Context()); err != nil || st.Rows != 4 || st.AnswerBytes != 0 {
				t.Errorf("stats %+v %v, want 4 keys and no answer", st, err)
			}
			if kind != "duck" {
				return
			}
			for _, p := range []string{path, path + ".wal"} {
				if b, err := os.ReadFile(p); err == nil && bytes.Contains(b, []byte("words of the role")) {
					t.Errorf("%s has the words", p)
				}
			}
		})
	}
}

// A record an older ahto wrote loses the answers of a role's calls when it is opened; the
// keys stay used, and the answer of any other call stays.
func TestRecordClearsOldAnswersOfARole(t *testing.T) {
	for _, kind := range tables {
		t.Run(kind, func(t *testing.T) {
			path := recordPath(t)
			var tbl record.Table = record.NewMemory()
			if kind == "duck" {
				tbl = stored(t, path)
			}
			old := map[string]string{"other": "/ahto.task.v1.TaskService/AddTask"}
			for method := range roleCalls() {
				old[method] = method
			}
			for scope, method := range old {
				if err := tbl.Insert(t.Context(), record.Row{Scope: scope, Method: method, Caller: "c", Print: []byte("p"), State: record.Pending, Epoch: "e"}); err != nil {
					t.Fatal(err)
				}
				if _, err := tbl.Settle(t.Context(), scope, []byte("answer"), true, time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			g, _ := serveWith(t, Settings{}, Options{Records: tbl})
			for scope := range old {
				r, found, err := g.rec.tbl.Get(t.Context(), scope)
				if err != nil || !found || r.State != record.Done || r.HasAnswer != (scope == "other") {
					t.Errorf("%s: found %v, %s, answer kept %v, %v", scope, found, r.State, r.HasAnswer, err)
				}
			}
			g.rec.mu.Lock() // the first prune of the gateway counts too
			size, rows := g.rec.size, g.rec.rows
			g.rec.mu.Unlock()
			if size != int64(len("answer")) || rows != 5 {
				t.Errorf("counted %d bytes and %d rows, want 6 and 5", size, rows)
			}
		})
	}
}

// Every rpc whose answer can hold an entry of a role is one of lessonMethods.
func TestLessonMethodsAreAllOfThem(t *testing.T) {
	entry := (&taskv1.RoleEntry{}).ProtoReflect().Descriptor().FullName()
	var holds func(m protoreflect.MessageDescriptor, seen map[protoreflect.FullName]bool) bool
	holds = func(m protoreflect.MessageDescriptor, seen map[protoreflect.FullName]bool) bool {
		if m.FullName() == entry {
			return true
		}
		if seen[m.FullName()] {
			return false
		}
		seen[m.FullName()] = true
		for i := range m.Fields().Len() {
			if f := m.Fields().Get(i).Message(); f != nil && holds(f, seen) {
				return true
			}
		}
		return false
	}
	found := 0
	for _, rpc := range CatalogRpcs() {
		if !holds(rpc.Method.Output(), map[protoreflect.FullName]bool{}) {
			continue
		}
		found++
		if !slices.Contains(lessonMethods, rpc.FullMethod()) {
			t.Errorf("%s answers with entries of a role and is not in lessonMethods", rpc.FullMethod())
		}
	}
	if found != len(lessonMethods) {
		t.Errorf("%d calls answer with entries of a role, lessonMethods has %d", found, len(lessonMethods))
	}
}

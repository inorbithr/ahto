package task

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rs/zerolog"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/protocol/record"
	"github.com/inorbithr/ahto/src/protocol/transcode"
	"github.com/inorbithr/ahto/src/testmcp"
)

// Every rpc of the task service that answers tasks can answer them short (atlas/rfc/0020): its
// request has "view" and its response says "short". A new rpc fails here until it has both, or
// is named below with its reason.
func TestEveryTaskAnswerHasAShortForm(t *testing.T) {
	whole := map[protoreflect.Name]string{
		"GetTask":     "one task, read whole on purpose",
		"Export":      "the copy of the store",
		"Import":      "takes an export back",
		"WatchTasks":  "the log's own operations",
		"ListHistory": "the log's own operations",
	}
	var holdsTask func(d protoreflect.MessageDescriptor, seen map[protoreflect.FullName]bool) bool
	holdsTask = func(d protoreflect.MessageDescriptor, seen map[protoreflect.FullName]bool) bool {
		if d.FullName() == "ahto.task.v1.Task" {
			return true
		}
		if seen[d.FullName()] {
			return false
		}
		seen[d.FullName()] = true
		for f, i := d.Fields(), 0; i < f.Len(); i++ {
			if m := f.Get(i).Message(); m != nil && holdsTask(m, seen) {
				return true
			}
		}
		return false
	}
	methods := taskv1.File_ahto_task_v1_task_proto.Services().ByName("TaskService").Methods()
	found := 0
	for i := 0; i < methods.Len(); i++ {
		m := methods.Get(i)
		if whole[m.Name()] != "" || !holdsTask(m.Output(), map[protoreflect.FullName]bool{}) {
			continue
		}
		found++
		view := m.Input().Fields().ByName("view")
		if view == nil || view.Enum() == nil || view.Enum().FullName() != "ahto.task.v1.TaskView" {
			t.Errorf("%s answers tasks and its request has no TaskView view", m.Name())
		}
		if short := m.Output().Fields().ByName("short"); short == nil || short.Kind() != protoreflect.BoolKind {
			t.Errorf("%s answers tasks and its response has no bool short", m.Name())
		}
	}
	if found < 11 {
		t.Errorf("only %d rpcs answer tasks: the walk is broken", found)
	}
}

// The short form skips the long columns by rewriting rowColumns: the rewrite must still match.
func TestShortColumns(t *testing.T) {
	if strings.Contains(shortColumns, "t.body") || strings.Contains(shortColumns, "t.acceptance") || strings.Contains(shortColumns, "t.evidence") {
		t.Fatalf("short columns still read the long text: %s", shortColumns)
	}
	if got, want := strings.Count(shortColumns, ","), strings.Count(rowColumns, ","); got != want {
		t.Fatalf("short columns: %d commas, want %d", got, want)
	}
}

// keptRecords is a request record that says it is stored, so a keyed write is replayed.
type keptRecords struct{ *record.Memory }

func (keptRecords) Stored() {}

// shortStore is 50 tasks of real size: titles of a line, bodies of 1 to 3 kB, five criteria; some
// with a day and an assignee, every fifth waiting for the one before it.
func shortStore(t testing.TB) (*Store, []string) {
	t.Helper()
	st := openStore(t)
	root := add(t, st, "", "Ship the short answers").GetId()
	ids := []string{root}
	for i := 1; i < 50; i++ {
		task := add(t, st, root, fmt.Sprintf("Cut the answer of list %02d to the fields an agent reads", i), func(r *taskv1.AddTaskRequest) {
			r.State = taskv1.State_STATE_READY
			r.Body = strings.Repeat("Why this matters and what was measured before. ", 22+i%3*21)
			for c := range 5 {
				r.Acceptance = append(r.Acceptance, fmt.Sprintf("Criterion %d holds and a test proves it on a real store", c))
			}
			if i%7 == 0 {
				r.DueOn = "2027-01-15"
			}
			if i == 3 {
				r.DueOn = "2020-01-01" // late: a plan names it
			}
			if i%10 == 0 {
				r.Assignee = "engineer"
			}
		}).GetId()
		if i%5 == 0 {
			if err := link(t, st, task, ids[len(ids)-1]); err != nil {
				t.Fatal(err)
			}
		}
		ids = append(ids, task)
	}
	return st, ids
}

// Over MCP a list, a tree and a write answer short tasks unless the call asks for whole ones;
// REST stays whole; the redaction judges the whole task before it is cut; a keyed replay stays short.
func TestShortAnswers(t *testing.T) {
	st, ids := shortStore(t)
	local, err := NewServer(st, nil).Local()
	if err != nil {
		t.Fatal(err)
	}
	var cutEarly atomic.Int32 // answers the redaction saw already cut (only a cut sets the mark): it judges by fields a cut drops
	redact := func(*protocol.Caller, *transcode.Rpc) func(proto.Message) error {
		return func(m proto.Message) error {
			// The answer is a dynamic message: read it as JSON.
			raw, err := transcode.ToJSON(m)
			if strings.Contains(string(raw), `"short":true`) {
				cutEarly.Add(1)
			}
			return err
		}
	}
	g, err := protocol.New(t.Context(), protocol.Settings{}, protocol.Options{Version: "test", Logger: zerolog.Nop(), Local: []protocol.Local{local}, Redact: redact, Records: keptRecords{record.NewMemory()}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	hs := httptest.NewServer(g.Router())
	t.Cleanup(hs.Close)
	session := testmcp.Session(t, hs.URL+"/mcp?tools=all", nil)

	call := func(tool string, args map[string]any) string {
		t.Helper()
		res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil || res.IsError {
			t.Fatalf("%s: %v %s", tool, err, res.Content[0].(*mcp.TextContent).Text)
		}
		return res.Content[0].(*mcp.TextContent).Text
	}
	// The keys a task may have in a short answer.
	allowed := []string{"id", "parent_id", "title", "state", "due_on", "assignee", "waits_for"}
	var check func(tool string, v any)
	check = func(tool string, v any) {
		switch v := v.(type) {
		case []any:
			for _, x := range v {
				check(tool, x)
			}
		case map[string]any:
			_, isItem := v["task_id"] // a plan's item of a day is not a task
			if _, isTask := v["title"]; isTask && !isItem {
				for k := range v {
					if !slices.Contains(allowed, k) {
						t.Errorf("%s: a short task has %q", tool, k)
					}
				}
				return
			}
			for _, x := range v {
				check(tool, x)
			}
		}
	}
	measure := func(tool string, args map[string]any) (short, whole string) {
		t.Helper()
		short = call(tool, args)
		var out map[string]any
		if err := json.Unmarshal([]byte(short), &out); err != nil {
			t.Fatalf("%s: %v: %s", tool, err, short)
		}
		if out["short"] != true {
			t.Errorf("%s does not say its answer is short: %.200s", tool, short)
		}
		check(tool, out)
		w := map[string]any{"view": "TASK_VIEW_WHOLE", "max_bytes": 1 << 20}
		for k, v := range args {
			w[k] = v
		}
		whole = call(tool, w)
		// A plan names a late task without its body, whole or short.
		if tool != "task_plan_tasks" && !strings.Contains(whole, `"body"`) || strings.Contains(whole, `"short"`) {
			t.Errorf("%s whole: %.300s", tool, whole)
		}
		t.Logf("%s: whole %d B, short %d B (%d tokens)", tool, len(whole), len(short), len(short)/4)
		return short, whole
	}

	tools, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		if tool.Name != "task_list_tasks" {
			continue
		}
		raw, err := json.Marshal(tool)
		if err != nil {
			t.Fatal(err)
		}
		// The brief list cuts the description to a sentence and keeps view's own.
		if !strings.Contains(string(raw), "TASK_VIEW_WHOLE for whole tasks") {
			t.Errorf("the tool does not say how to ask for whole tasks: %s", raw)
		}
	}
	list, _ := measure("task_list_tasks", map[string]any{"page_size": 50})
	if n := strings.Count(list, `"title"`); n != 50 {
		t.Fatalf("list has %d tasks, want 50", n)
	}
	if !strings.Contains(list, `"waits_for":["`+ids[4]+`"]`) {
		t.Errorf("list does not say what a task waits for: %.400s", list)
	}
	// The brief asks for 2,000 tokens; titles of 55 characters put 50 tasks just over (see the RFC).
	if len(list)/4 >= 2300 {
		t.Errorf("50 short tasks are %d tokens", len(list)/4)
	}
	measure("task_get_tree", map[string]any{})
	measure("task_list_next", map[string]any{})
	added, _ := measure("task_update_task", map[string]any{"id": ids[5], "task": map[string]any{"assignee": "engineer"}, "update_mask": "assignee"})
	if !strings.Contains(added, `"waits_for":["`+ids[4]+`"]`) {
		t.Errorf("a write does not say what the task waits for: %s", added)
	}
	plan, _ := measure("task_plan_tasks", map[string]any{})
	if !strings.Contains(plan, `"state":"STATE_READY"`) {
		t.Errorf("a late task of a plan has no state: %.600s", plan)
	}
	measure("task_get_chain", map[string]any{})
	if n := cutEarly.Load(); n != 0 {
		t.Errorf("the redaction saw %d answers already cut", n)
	}

	// REST stays whole unless asked.
	get := func(path string) string {
		t.Helper()
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, hs.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		raw, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	if rest := get("/v1/tasks?page_size=3"); !strings.Contains(rest, `"body":"Why`) || !strings.Contains(rest, `"short":false`) {
		t.Errorf("REST list is not whole: %.300s", rest)
	}
	// A keyed write sent twice answers short both times: the second is the stored answer.
	add := func() string {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, hs.URL+"/v1/tasks", strings.NewReader(`{"title":"Once","view":"TASK_VIEW_SHORT"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Idempotency-Key", "short-replay-1")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		raw, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return res.Header.Get("Idempotency-Replayed") + " " + string(raw)
	}
	first, again := add(), add()
	if !strings.HasPrefix(again, "true ") {
		t.Errorf("the second keyed write is not a replay: %s", again)
	}
	for _, raw := range []string{first, again} {
		if !strings.Contains(raw, `"short":true`) || strings.Contains(raw, `"created_at"`) {
			t.Errorf("keyed write answers %s", raw)
		}
	}
	if rest := get("/v1/tasks?page_size=3&view=TASK_VIEW_SHORT"); strings.Contains(rest, `"body"`) || !strings.Contains(rest, `"short":true`) {
		t.Errorf("REST short list: %.300s", rest)
	}
}

package cli

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	ucli "github.com/urfave/cli/v3"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/restartlog"
	"github.com/inorbithr/ahto/src/task"
)

// taskCLI runs ahto task with the store at path and fails the test on an error.
func taskCLI(t *testing.T, conf string) func(args ...string) string {
	return func(args ...string) string {
		t.Helper()
		out, err := runCLI(t, conf, append([]string{"task"}, args...)...)
		if err != nil {
			t.Fatalf("task %v: %v", args, err)
		}
		return out
	}
}

// idOf reads the id of the task a write answers as json.
func idOf(t *testing.T, out string) string {
	t.Helper()
	var doc struct {
		Task struct {
			ID      string `json:"id"`
			State   string `json:"state"`
			Version string `json:"version"`
		} `json:"task"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil || doc.Task.ID == "" {
		t.Fatalf("no task in %q: %v", out, err)
	}
	return doc.Task.ID
}

// ahto task opens the store in its own process: it adds, changes, moves and links
// tasks, plans them by day, prints the longest chain and the late ones, and moves the
// whole log to another node through export and import. Errors are plain messages.
func TestTaskCommand(t *testing.T) {
	dir := t.TempDir()
	conf := "tasks:\n  path: " + filepath.Join(dir, "a.duckdb") + "\n"
	ahto := taskCLI(t, conf)

	project := idOf(t, ahto("add", "ship", "the", "release", "--due", "2026-12-03", "-o", "json"))
	build := idOf(t, ahto("add", "build", "--parent", project, "--hours", "6", "-o", "json"))
	docs := idOf(t, ahto("add", "write the docs", "--parent", project, "--hours", "4", "--due", "2026-12-02", "--state", "ready", "-o", "json"))
	stray := idOf(t, ahto("add", "stray", "--hours", "2", "-o", "json"))
	ahto("link", docs, build)

	// The json is the gateway's REST json: proto names, enums by name.
	if out := ahto("get", docs, "-o", "json"); !strings.Contains(out, `"state": "STATE_READY"`) || !strings.Contains(out, `"due_on": "2026-12-02"`) {
		t.Errorf("get json:\n%s", out)
	}
	// The text answer shows pr, acceptance and evidence too, as json and MCP do.
	shown := idOf(t, ahto("add", "shown", "--accept", "works", "--accept", "documented", "-o", "json"))
	ahto("state", shown, "review", "--pr", "https://example.com/pull/1", "--evidence", "ran it")
	out := ahto("get", shown)
	for _, want := range []string{"pr", "https://example.com/pull/1", "acceptance", "works; documented", "evidence", "ran it"} {
		if !strings.Contains(out, want) {
			t.Errorf("get text lacks %q:\n%s", want, out)
		}
	}
	if out := ahto("list"); !strings.Contains(out, "ship the release") || !strings.Contains(out, "stray") || strings.Contains(out, "build") {
		t.Errorf("list of the roots:\n%s", out)
	}
	if out := ahto("list", project, "--state", "ready", "-o", "csv"); strings.TrimSpace(out) != "ID,STATE,HOURS,DUE,TITLE\n"+docs+",ready,4,2026-12-02,write the docs" {
		t.Errorf("list of the ready children:\n%s", out)
	}
	if out := ahto("tree", project); !strings.Contains(out, "0/2") || !strings.Contains(out, "  build") {
		t.Errorf("tree:\n%s", out)
	}

	// update sets only the flags given; move makes the stray a child of the project.
	ahto("update", stray, "--title", "tidy up", "--due", "2026-12-01")
	ahto("move", stray, "--parent", project, "--before", build)
	if out := ahto("list", project, "-o", "csv"); !strings.Contains(out, stray+",backlog,2,2026-12-01,tidy up\n"+build) {
		t.Errorf("after update and move:\n%s", out)
	}
	if out := ahto("rollup", project, "-o", "csv"); strings.TrimSpace(out) != "TOTAL,DONE,DROPPED,HOURS,LATEST_DUE\n3,0,0,12,2026-12-02" {
		t.Errorf("rollup:\n%s", out)
	}

	// The build must come before the docs it blocks; the docs end after their due day.
	plan := ahto("plan", project, "--start", "2026-12-01", "--hours-per-day", "4", "-o", "csv")
	want := "DAY,HOURS,TASK,DUE,NOTE,ID\n" +
		"2026-12-01,2,tidy up,2026-12-01,ends," + stray + "\n" +
		"2026-12-01,2,build,-,-," + build + "\n" +
		"2026-12-02,4,build,-,ends," + build + "\n" +
		"2026-12-03,4,write the docs,2026-12-02,ends," + docs + "\n" +
		"-,-,write the docs,2026-12-02,\"after_due, ends 2026-12-03\"," + docs
	if strings.TrimSpace(plan) != want {
		t.Errorf("plan\n got %s\nwant %s", plan, want)
	}
	if out := ahto("chain", project, "-o", "csv"); !strings.Contains(out, "6,-,build,"+build+"\n4,2026-12-02,write the docs,"+docs) {
		t.Errorf("chain:\n%s", out)
	}
	if out := ahto("late", "--start", "2026-12-01", "--hours-per-day", "4"); !strings.Contains(out, "after_due") || !strings.Contains(out, docs) {
		t.Errorf("late:\n%s", out)
	}
	var days []map[string]any
	if err := json.Unmarshal([]byte(ahto("plan", project, "--start", "2026-12-01", "-o", "json")), &struct {
		Days *[]map[string]any `json:"days"`
	}{&days}); err != nil || len(days) != 2 {
		t.Errorf("plan json at 8 a day: %v %v", days, err)
	}

	// The docs wait for the build: ready lists nothing until the build is done.
	if out := ahto("ready", project, "-o", "csv"); strings.Contains(out, docs) {
		t.Errorf("docs ready before the build:\n%s", out)
	}
	ahto("state", build, "done", "--evidence", "it builds")
	if out := ahto("ready", project, "-o", "csv"); !strings.Contains(out, docs) {
		t.Errorf("docs not ready after the build:\n%s", out)
	}

	// Export to a file and import into another node's store; a second import adds nothing.
	file := filepath.Join(dir, "tasks.json")
	ahto("export", file)
	other := taskCLI(t, "tasks:\n  path: "+filepath.Join(dir, "b.duckdb")+"\n")
	if out := other("import", file, "-o", "csv"); !strings.HasPrefix(out, "ADDED,SKIPPED,TASKS\n") || strings.Contains(out, "\n0,") {
		t.Errorf("import:\n%s", out)
	}
	if out := other("import", file, "-o", "csv"); !strings.Contains(out, "\n0,") {
		t.Errorf("second import:\n%s", out)
	}
	if out := other("get", docs); !strings.Contains(out, "write the docs") {
		t.Errorf("the imported task:\n%s", out)
	}

	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte(`{"format":"other"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"task", "get", "missing"}, "missing"},
		{[]string{"task", "get"}, "name the task"},
		{[]string{"task", "state", docs, "done"}, "evidence"},
		{[]string{"task", "state", docs, "finished"}, "not one of"},
		{[]string{"task", "update", docs}, "name a field"},
		{[]string{"task", "plan", "--hours-per-day", "25"}, "hours_per_day"},
		{[]string{"task", "import", bad}, "format"},
		{[]string{"task", "link", docs, build, "--kind", "blocks"}, "not one of"},
	} {
		_, err := runCLI(t, conf, c.args...)
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "rpc error") {
			t.Errorf("%v: %v, want an error naming %q", c.args, err, c.want)
		}
	}
}

// A slice flag keeps a comma inside its value: --label, --accept and --evidence take
// one value per use, and a repeat adds the next.
func TestTaskCommandKeepsCommas(t *testing.T) {
	conf := "tasks:\n  path: " + filepath.Join(t.TempDir(), "a.duckdb") + "\n"
	ahto := taskCLI(t, conf)

	id := idOf(t, ahto("add", "ship", "--label", "web,api", "--label", "p1", "--accept", "builds, and tests pass", "-o", "json"))
	ahto("state", id, "done", "--evidence", "CI green, run 7")
	var doc struct {
		Task struct {
			Labels     []string `json:"labels"`
			Acceptance []string `json:"acceptance"`
			Evidence   []string `json:"evidence"`
		} `json:"task"`
	}
	if err := json.Unmarshal([]byte(ahto("get", id, "-o", "json")), &doc); err != nil {
		t.Fatal(err)
	}
	got := [][]string{doc.Task.Labels, doc.Task.Acceptance, doc.Task.Evidence}
	want := [][]string{{"web,api", "p1"}, {"builds, and tests pass"}, {"CI green, run 7"}}
	for i := range want {
		if strings.Join(got[i], "|") != strings.Join(want[i], "|") {
			t.Errorf("field %d: got %q, want %q", i, got[i], want[i])
		}
	}

	// A state filter still takes a comma list: no state name holds a comma.
	if out := ahto("list", "--state", "ready, done", "-o", "json"); !strings.Contains(out, id) {
		t.Errorf("--state ready, done left out the done task: %s", out)
	}
	if out := ahto("list", "--state", "backlog,doing", "-o", "json"); strings.Contains(out, id) {
		t.Errorf("--state backlog,doing listed the done task: %s", out)
	}

	// Every command keeps commas, not only ahto task.
	var walk func(c *ucli.Command)
	walk = func(c *ucli.Command) {
		if !c.DisableSliceFlagSeparator {
			t.Errorf("%s splits slice flags at commas", c.FullName())
		}
		for _, s := range c.Commands {
			walk(s)
		}
	}
	walk(New("test"))
}

// While another process holds the store, ahto task calls the gateway at
// protocol.listen; --gateway calls one without opening the store; with no gateway
// the error says both. A store held in this same process does not lock it from a
// second open, so a path that cannot be opened stands for the held one.
func TestTaskCommandGateway(t *testing.T) {
	dir := t.TempDir()
	st, err := task.Open(t.Context(), task.Settings{Path: filepath.Join(dir, "tasks.duckdb")}, task.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	local, err := task.NewServer(st, nil).Local()
	if err != nil {
		t.Fatal(err)
	}
	g, err := protocol.New(t.Context(), protocol.Settings{}, protocol.Options{Version: "test", Logger: zerolog.Nop(), Local: []protocol.Local{local}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	served := make(chan struct{})
	go func() { _ = protocol.ServeListener(ctx, g, lis); close(served) }()

	held := filepath.Join(dir, "file")
	if err := os.WriteFile(held, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	conf := "tasks:\n  path: " + filepath.Join(held, "tasks.duckdb") + "\nprotocol:\n  listen: " + lis.Addr().String() + "\n"
	ahto := taskCLI(t, conf)
	id := idOf(t, ahto("add", "through the gateway", "--hours", "3", "-o", "json"))
	if out := ahto("--gateway", lis.Addr().String(), "list", "-o", "csv"); !strings.Contains(out, id+",backlog,3,-,through the gateway") {
		t.Errorf("list through --gateway:\n%s", out)
	}
	// --listen is the same flag: `task tree --listen <addr>` dials that address, though
	// protocol.listen names another one and the store here is held.
	other := strings.Replace(conf, lis.Addr().String(), "127.0.0.1:1", 1)
	if out, err := runCLI(t, other, "task", "tree", "--listen", lis.Addr().String(), "-o", "csv"); err != nil || !strings.Contains(out, "through the gateway") {
		t.Errorf("tree through --listen: %v\n%s", err, out)
	}
	if _, err := runCLI(t, other, "task", "tree", "-o", "csv"); err == nil {
		t.Error("tree without --listen reached the gateway at protocol.listen 127.0.0.1:1")
	}
	if _, err := st.GetTask(t.Context(), &taskv1.GetTaskRequest{Id: id}); err != nil {
		t.Errorf("the gateway's store lacks the task: %v", err)
	}
	if _, err := runCLI(t, conf, "task", "get", "missing"); err == nil || strings.Contains(err.Error(), "rpc error") || !strings.Contains(err.Error(), "missing") {
		t.Errorf("a gateway error: %v", err)
	}

	cancel()
	<-served
	_, err = runCLI(t, conf, "task", "list")
	if err == nil || !strings.Contains(err.Error(), "task store") || !strings.Contains(err.Error(), "did not answer") {
		t.Errorf("with the store held and no gateway: %v", err)
	}
}

// A public gateway refuses the whole task service, even to a loopback caller that holds the
// write token: the tree is the owner's own (task.Server.store). So the nightly self-review
// (ahto self-review --nightly --gateway) cannot file tasks on the public demo; it needs a
// gateway that is not public (atlas/rfc/0040). The same call succeeds on a non-public one.
func TestTaskCommandGatewayPublic(t *testing.T) {
	for _, public := range []bool{false, true} {
		st, err := task.Open(t.Context(), task.Settings{Path: filepath.Join(t.TempDir(), "tasks.duckdb")}, task.Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		ts := task.NewServer(st, nil)
		ts.SetPublic(public)
		local, err := ts.Local()
		if err != nil {
			t.Fatal(err)
		}
		g, err := protocol.New(t.Context(), protocol.Settings{WriteToken: testWriteToken}, protocol.Options{Version: "test", Logger: zerolog.Nop(), Public: public, Local: []protocol.Local{local}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(g.Close)
		lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		go func() { _ = protocol.ServeListener(ctx, g, lis) }()

		_, err = runCLI(t, "", "task", "--gateway", lis.Addr().String(), "add", "from the nightly run")
		switch {
		case public && (err == nil || !strings.Contains(err.Error(), "public")):
			t.Errorf("public gateway, loopback caller with the write token: task add = %v, want the public refusal", err)
		case !public && err != nil:
			t.Errorf("non-public gateway, loopback caller with the write token: task add: %v", err)
		}
	}
}

func TestGatewayAddr(t *testing.T) {
	for listen, want := range map[string]string{
		"127.0.0.1:8080": "127.0.0.1:8080", "0.0.0.0:8080": "127.0.0.1:8080", ":8080": "127.0.0.1:8080",
		"[::]:8080": "127.0.0.1:8080", "[::1]:9": "[::1]:9", "localhost:9": "localhost:9",
	} {
		if got := gatewayAddr(listen); got != want {
			t.Errorf("gatewayAddr(%q) = %q, want %q", listen, got, want)
		}
	}
}

// A gateway started with `serve --listen <other port>` records its address in the restart
// record; `task tree` with no flags and no protocol.listen finds it there. After a clean stop the
// record is empty and the failure is one line that names --listen.
func TestTaskCommandFindsRecordedGateway(t *testing.T) {
	dir := t.TempDir()
	st, err := task.Open(t.Context(), task.Settings{Path: filepath.Join(dir, "tasks.duckdb")}, task.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	srv := task.NewServer(st, nil)
	local, err := srv.Local()
	if err != nil {
		t.Fatal(err)
	}
	g, err := protocol.New(t.Context(), protocol.Settings{}, protocol.Options{Version: "test", Logger: zerolog.Nop(), Local: []protocol.Local{local}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	served := make(chan struct{})
	go func() { _ = protocol.ServeListener(ctx, g, lis); close(served) }()
	if _, err := srv.AddTask(t.Context(), &taskv1.AddTaskRequest{Title: "found by record"}); err != nil {
		t.Fatal(err)
	}

	held := filepath.Join(dir, "file")
	if err := os.WriteFile(held, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	lakeDir := filepath.Join(dir, "share", "lake")
	conf := "tasks:\n  path: " + filepath.Join(held, "tasks.duckdb") + "\nlake:\n  dir: " + lakeDir + "\n"
	var cfg Settings
	cfg.Lake.Dir = lakeDir
	_, run := beginRestarts(t.Context(), cfg, lis.Addr().String())
	if out, err := runCLI(t, conf, "task", "tree", "-o", "csv"); err != nil || !strings.Contains(out, "found by record") {
		t.Errorf("tree with the address in the record: %v\n%s", err, out)
	}
	if err := run.Stop(); err != nil {
		t.Fatal(err)
	}
	_, err = runCLI(t, conf, "task", "tree", "-o", "csv")
	if err == nil || !strings.Contains(err.Error(), "--listen") || !strings.Contains(err.Error(), "AHTO_PROTOCOL_LISTEN") {
		t.Errorf("tree after a clean stop: %v", err)
	}
	cancel()
	<-served
}

// A record left by a killed gateway does not shadow the default address: gatewayListen
// ignores it once its beat is old, and a fresh one of a live process is used.
func TestGatewayListenIgnoresStaleRecord(t *testing.T) {
	var cfg Settings
	cfg.Lake.Dir = filepath.Join(t.TempDir(), "share", "lake")
	cfg.Protocol.Listen = protocol.DefaultListen
	cmd := &ucli.Command{Name: "x"}
	path := restartsPath(cfg.Lake.Dir)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Minute)
	r, _, err := restartlog.Begin(path, restartlog.Options{Now: func() time.Time { return old }, Listen: "127.0.0.1:9"})
	if err != nil {
		t.Fatal(err)
	}
	r.Abandon()
	if got := gatewayListen(cfg, cmd); got != protocol.DefaultListen {
		t.Errorf("a stale record shadowed the default: %q", got)
	}
	r, _, err = restartlog.Begin(path, restartlog.Options{Listen: "127.0.0.1:9"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Abandon()
	if got := gatewayListen(cfg, cmd); got != "127.0.0.1:9" {
		t.Errorf("a live record was ignored: %q", got)
	}
}

// --issue links a GitHub issue (owner/repo#n or its address), get prints it with what this
// node read, none removes it, and sync is off (and makes no request) until
// tasks.issues.repos names a repository.
func TestTaskIssueLink(t *testing.T) {
	conf := "tasks:\n  path: " + filepath.Join(t.TempDir(), "tasks.duckdb") + "\n"
	ahto := taskCLI(t, conf)
	id := idOf(t, ahto("add", "linked", "--issue", "acme/app#12", "-o", "json"))
	out := ahto("get", id)
	for _, want := range []string{"github.com/acme/app#12", "https://github.com/acme/app/issues/12", "unknown"} {
		if !strings.Contains(out, want) {
			t.Errorf("get lacks %q:\n%s", want, out)
		}
	}
	ahto("update", id, "--issue", "https://github.com/acme/app/issues/13")
	if out := ahto("get", id); !strings.Contains(out, "app#13") {
		t.Errorf("update did not replace the link:\n%s", out)
	}
	ahto("update", id, "--issue", "none")
	if out := ahto("get", id); strings.Contains(out, "github.com/acme") {
		t.Errorf("none did not remove the link:\n%s", out)
	}
	if _, err := runCLI(t, conf, "task", "add", "x", "--issue", "not an issue"); err == nil || !strings.Contains(err.Error(), "--issue") {
		t.Errorf("a bad --issue: %v", err)
	}
	// --issue create files only when asked, and a refusal still adds the task.
	out = ahto("add", "ask for an issue", "--repo", "github.com/acme/app", "--issue", "create", "-o", "json")
	if got := idOf(t, out); got == "" || strings.Contains(ahto("get", got), "github.com/acme/app#") {
		t.Errorf("a refused create linked an issue or made no task:\n%s", out)
	}
	if _, err := runCLI(t, conf, "task", "update", id, "--issue", "create"); err == nil || !strings.Contains(err.Error(), "tasks.issues.repos") {
		t.Errorf("update --issue create with filing off: %v", err)
	}
	if _, err := runCLI(t, conf, "task", "sync"); err == nil || !strings.Contains(err.Error(), "tasks.issues.repos") {
		t.Errorf("sync with no repos: %v", err)
	}
}

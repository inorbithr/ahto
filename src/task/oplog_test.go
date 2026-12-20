package task

import (
	"errors"
	"strings"
	"testing"
	"time"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/internal/ulid"
)

// Vectors computed outside Go from the documented inputs, so a change to either hash
// breaks a test instead of moving every op id with it.
const (
	vecV1Create  = "c314c42062b0858b0b0bb6d721c083319b66a23bdeae9e6722bc3ca4460302ad"
	vecV1Comment = "60e94848b26c2130c7bfcb112dc1875ecb467d1df9c004f1f38c0e04587a6dcf"
	vecV3Task    = "975981a432dfefbc3c8981a189ca89b107634258e87ed4a1fc133753cd48bad3"
	vecV3Art     = "ee67c4642323e975ca7261551d960b38168d10b324b33d8f72e8a6f3ae2ccbdb"
)

func v1Create() *op {
	return &op{Peer: "peer-a", Seq: 1, HLC: "000000000001000-00000", Task: "01JROOT", Kind: "create",
		Body: `{"title":"Old","rank":"a0","state":"ready"}`}
}

func v1Comment() *op {
	return &op{Peer: "peer-a", Seq: 2, HLC: "000000000001001-00000", Task: "01JROOT", Kind: "comment", Body: `{"text":"hello"}`}
}

func v3Task() *op {
	return &op{Peer: "peer-a", Seq: 3, HLC: "000000000001002-00000", Task: "01JROOT", Kind: "comment",
		Body: `{"text":"hi"}`, Scope: "01JROOT", Network: "net", PrevHash: "prevhash"}
}

func v3Art() *op {
	return &op{Peer: "peer-a", Seq: 4, HLC: "000000000001003-00000", Task: "01JART", Kind: "artifact.create",
		Body: `{"title":"T"}`, Scope: "artifact:01JART", Network: "net", PrevHash: "prevhash"}
}

// A v1 op hashes as it always did: the old formula, byte for byte.
func TestOpHashV1Unchanged(t *testing.T) {
	for name, tc := range map[string]struct {
		o    *op
		want string
	}{"create": {v1Create(), vecV1Create}, "comment": {v1Comment(), vecV1Comment}} {
		if got := tc.o.hash(); got != tc.want {
			t.Errorf("%s: v1 hash = %s, want %s", name, got, tc.want)
		}
	}
}

// A task op in its tree's scope and an artifact op have fixed v3 ids.
func TestOpHashV3Vectors(t *testing.T) {
	if got := v3Task().hash(); got != vecV3Task {
		t.Errorf("task v3 hash = %s, want %s", got, vecV3Task)
	}
	if got := v3Art().hash(); got != vecV3Art {
		t.Errorf("artifact v3 hash = %s, want %s", got, vecV3Art)
	}
}

// The artifact id, the network, the author and the scope text each move the id.
func TestOpHashV3Inputs(t *testing.T) {
	base := v3Art().hash()
	for name, edit := range map[string]func(*op){
		"artifact id": func(o *op) { o.Task, o.Scope = "01JOTHER", "artifact:01JOTHER" },
		"network":     func(o *op) { o.Network = "other" },
		"author":      func(o *op) { o.Peer = "peer-b" },
		"prev_hash":   func(o *op) { o.PrevHash = "x" },
		"scope":       func(o *op) { o.Scope = "01JROOT" },
	} {
		o := v3Art()
		edit(o)
		if o.hash() == base {
			t.Errorf("changing the %s left the op id as it was", name)
		}
	}
	// The v3 input is not the v1 input with fields added: the same op in v1 and v3 differs.
	o := v3Task()
	v1 := *o
	v1.Scope, v1.Network, v1.PrevHash = "", "", ""
	if o.hash() == v1.hash() {
		t.Error("a scoped op hashes as its v1 form")
	}
}

func TestCheckScope(t *testing.T) {
	for name, tc := range map[string]struct {
		edit    func(*op)
		wantErr bool
	}{
		"v1 task op":                  {func(*op) {}, false},
		"v1 artifact op":              {func(o *op) { o.Kind = "artifact.create" }, true},
		"v1 op with a network":        {func(o *op) { o.Network = "net" }, true},
		"v1 op with prev_hash":        {func(o *op) { o.PrevHash = "p" }, true},
		"task op in a task scope":     {func(o *op) { o.Scope = "01JROOT" }, false},
		"artifact op in a task scope": {func(o *op) { o.Scope, o.Kind = "01JROOT", "artifact.comment" }, true},
		"task op in an artifact":      {func(o *op) { o.Scope = "artifact:01JROOT" }, true},
		"artifact op in its scope":    {func(o *op) { o.Scope, o.Kind = "artifact:01JROOT", "artifact.comment" }, false},
		"artifact op, other artifact": {func(o *op) { o.Scope, o.Kind = "artifact:01JOTHER", "artifact.comment" }, true},
		"empty artifact id":           {func(o *op) { o.Scope, o.Kind, o.Task = "artifact:", "artifact.comment", "" }, true},
		"project scope is reserved":   {func(o *op) { o.Scope = "project:01JP" }, true},
		"colon in a task scope":       {func(o *op) { o.Scope = "a:b" }, true},
	} {
		o := v1Comment()
		tc.edit(o)
		err := checkScope(o)
		if (err != nil) != tc.wantErr || err != nil && !errors.Is(err, errBadScope) {
			t.Errorf("%s: checkScope = %v, wantErr %v", name, err, tc.wantErr)
		}
	}
}

// Task ids are ULIDs and never hold ':', so the scope spellings "<task id>",
// "artifact:<id>" and "project:<id>" cannot collide. This fails if the alphabet changes.
func TestTaskIDsHaveNoColon(t *testing.T) {
	now := time.Now()
	for i := range 2000 {
		id := ulid.New(now.Add(time.Duration(i) * time.Millisecond))
		if strings.ContainsRune(id, ':') || len(id) != 26 {
			t.Fatalf("ulid %q holds ':' or is not 26 characters", id)
		}
	}
}

// checkOp refuses a bad scope before anything else, and an artifact kind in its own
// scope until a phase lists the kind (unknown, as an older gateway sees it).
func TestCheckOpScope(t *testing.T) {
	bad := v3Task()
	bad.Kind, bad.Body = "artifact.comment", `{"text":"x"}`
	bad.ID = bad.hash()
	if err := checkOp(bad); !errors.Is(err, errBadScope) {
		t.Errorf("artifact op in a task scope: %v, want bad_scope", err)
	}
	art := v3Art()
	art.ID = art.hash()
	err := checkOp(art)
	if err == nil || errors.Is(err, errBadScope) || !strings.Contains(err.Error(), "is not an op kind") {
		t.Errorf("artifact op in its scope: %v, want the unknown kind refusal", err)
	}
}

// Ops written before scopes verify and import with their ids unchanged, and export back
// byte for byte.
func TestOldLogFixtureImports(t *testing.T) {
	ctx := t.Context()
	st := openStore(t)
	var ops []*taskv1.Op
	for _, o := range []*op{v1Create(), v1Comment()} {
		o.ID = o.hash()
		ops = append(ops, o.proto())
	}
	if ops[0].GetOpId() != vecV1Create || ops[1].GetOpId() != vecV1Comment {
		t.Fatal("the fixture ids are not the vectors")
	}
	imp, err := st.Import(ctx, &taskv1.ImportRequest{Export: &taskv1.TaskExport{Format: Format, PeerId: "peer-a", Ops: ops}})
	if err != nil || imp.GetAdded() != 2 {
		t.Fatalf("import = %v, %v", imp, err)
	}
	ex, err := st.Export(ctx, &taskv1.ExportRequest{})
	if err != nil || len(ex.GetExport().GetOps()) != 2 {
		t.Fatalf("export = %v, %v", ex, err)
	}
	for i, p := range ex.GetExport().GetOps() {
		if p.GetOpId() != ops[i].GetOpId() || p.GetScope() != "" || p.GetNetwork() != "" || p.GetPrevHash() != "" {
			t.Errorf("op %d came back as %v", i, p)
		}
		if o := opFrom(p); o.hash() != o.ID {
			t.Errorf("op %d no longer verifies", i)
		}
	}
}

// An op already in the file when the columns arrive reads back with empty v3 fields.
func TestOldRowReadsAsV1(t *testing.T) {
	st := openStore(t)
	ctx := t.Context()
	o := v1Create()
	o.ID = o.hash()
	if _, err := st.db.ExecContext(ctx, `INSERT INTO task_ops (op_id, peer_id, seq, hlc, task_id, kind, body, sig) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		o.ID, o.Peer, o.Seq, o.HLC, o.Task, o.Kind, o.Body, o.Sig); err != nil {
		t.Fatal(err)
	}
	got, err := scanOp(st.db.QueryRowContext(ctx, `SELECT `+opColumns+` FROM task_ops WHERE op_id = ?`, o.ID))
	if err != nil {
		t.Fatal(err)
	}
	if got.Scope != "" || got.Network != "" || got.PrevHash != "" || got.hash() != o.ID {
		t.Errorf("old row = %+v", got)
	}
}

// A scoped op survives the proto, the table and the export, and a changed scope is refused.
func TestScopedOpRoundTripsAndTamperIsRefused(t *testing.T) {
	ctx := t.Context()
	st := openStore(t)
	create := v1Create()
	create.ID = create.hash()
	root := v3Task()
	root.Task, root.Scope = "01JROOT", "01JROOT"
	root.ID = root.hash()
	imp, err := st.Import(ctx, &taskv1.ImportRequest{Export: &taskv1.TaskExport{Format: Format, PeerId: "peer-a", Ops: []*taskv1.Op{create.proto(), root.proto()}}})
	if err != nil || imp.GetAdded() != 2 {
		t.Fatalf("import = %v, %v", imp, err)
	}
	ex, _ := st.Export(ctx, &taskv1.ExportRequest{})
	var found bool
	for _, p := range ex.GetExport().GetOps() {
		if p.GetOpId() == root.ID {
			found = p.GetScope() == "01JROOT" && p.GetNetwork() == "net" && p.GetPrevHash() == "prevhash"
		}
	}
	if !found {
		t.Fatal("the scoped op did not come back with its fields")
	}
	tampered := root.proto()
	tampered.Scope = "01JOTHER"
	other := openStore(t)
	if _, err := other.Import(ctx, &taskv1.ImportRequest{Export: &taskv1.TaskExport{Format: Format, PeerId: "peer-a", Ops: []*taskv1.Op{create.proto(), tampered}}}); err == nil {
		t.Error("an op with a changed scope was imported")
	}
}

// A node's own writes stay v1 until a network exists to chain them.
func TestLocalWritesStayV1(t *testing.T) {
	st := openStore(t)
	ctx := t.Context()
	if _, err := st.AddTask(ctx, &taskv1.AddTaskRequest{Title: "local"}); err != nil {
		t.Fatal(err)
	}
	ops, err := st.ops(ctx, `SELECT `+opColumns+` FROM task_ops`)
	if err != nil || len(ops) == 0 {
		t.Fatalf("ops = %v, %v", ops, err)
	}
	for _, o := range ops {
		if o.Scope != "" || o.hash() != o.ID {
			t.Errorf("local op %s has scope %q or does not verify", o.ID, o.Scope)
		}
	}
}

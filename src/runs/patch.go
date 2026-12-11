package runs

import (
	"context"
	"database/sql"
	"fmt"
	"iter"

	driver "github.com/duckdb/duckdb-go/v2"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
)

// KindPatch is the kind of the event that carries a run's patch summary (AddPatch).
const KindPatch = "patch"

// MaxListed is the most entries the store keeps of each list of a patch; the sandbox
// cuts its lists there already (agent.MaxListed), a peer's lists are cut here too.
const MaxListed = 1000

// Patch is what a run changed, as the store keeps it: the files, the commands the agent
// ran, the hosts its sandbox reached, and the hash of the diff against the commit it
// started from. The diff itself is not kept.
type Patch struct {
	Files      []string
	Commands   []string
	Hosts      []string
	BaseCommit string
	// DiffSHA256 is the SHA-256 of the whole diff, in hex.
	DiffSHA256 string
	// Truncated is set when the diff was cut at its size limit.
	Truncated bool
	// RefusedHosts are the hosts the sandbox asked its egress gate for and was refused.
	RefusedHosts []string
	// ListsCut is set when Files, Commands, Hosts or RefusedHosts was cut at MaxListed.
	ListsCut bool
}

// cleaned is p as the store keeps it: each list cut at MaxListed and each text cleaned
// like an event's text.
func (p Patch) cleaned() Patch {
	list := func(in []string) []string {
		if len(in) > MaxListed {
			in, p.ListsCut = in[:MaxListed], true
		}
		out := make([]string, len(in))
		for i, s := range in {
			out[i] = clean(s)
		}
		return out
	}
	p.Files, p.Commands, p.Hosts, p.RefusedHosts = list(p.Files), list(p.Commands), list(p.Hosts), list(p.RefusedHosts)
	p.BaseCommit, p.DiffSHA256 = clean(p.BaseCommit), clean(p.DiffSHA256)
	return p
}

// AddPatch appends the patch event of a run, with text, and keeps its patch summary p
// in the same transaction, in place of any it had.
func (st *Store) AddPatch(ctx context.Context, id, text string, p Patch) (Event, error) {
	p = p.cleaned()
	return st.addEvent(ctx, id, KindPatch, text, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO run_patches VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, p.Files, p.Commands, p.Hosts, p.RefusedHosts, p.BaseCommit, p.DiffSHA256, p.Truncated, p.ListsCut)
		return err
	})
}

// A View is a read of the run table that the query engine serves as a table of the
// same name (src/query): its columns and the select that gives them.
type View struct {
	Name    string
	Columns []duckdb.Column
	sel     string
}

func col(name string, t driver.Type) duckdb.Column { return duckdb.Column{Name: name, Type: t} }

func list(name string) duckdb.Column {
	return duckdb.Column{Name: name, Type: driver.TYPE_VARCHAR, List: true}
}

const (
	vText = driver.TYPE_VARCHAR
	vTime = driver.TYPE_TIMESTAMP_TZ
	vInt  = driver.TYPE_BIGINT
	vBool = driver.TYPE_BOOLEAN
)

// Views are the run table as SQL reads it: every run, every event, one row per run
// with what it changed, and every decision of the decide service. Each select reads the live store, so a query sees a running
// run and its events so far.
var Views = []View{
	{
		Name: "runs",
		Columns: []duckdb.Column{
			col("id", vText), col("task_id", vText), col("agent", vText), col("base_commit", vText), col("provider", vText),
			col("repo", vText), col("peer", vText), col("state", vText), col("created_at", vTime), col("queued_at", vTime),
			col("assigned_at", vTime), col("started_at", vTime), col("ended_at", vTime), col("lease_until", vTime),
			col("exit_code", driver.TYPE_INTEGER), col("error", vText), col("last_seq", vInt),
			col("model", vText), col("input_tokens", vInt), col("output_tokens", vInt), col("cached_tokens", vInt),
			col("cost_usd", driver.TYPE_DOUBLE), col("cost_known", vBool), col("turns", driver.TYPE_INTEGER),
			col("tool_calls", driver.TYPE_INTEGER), col("failed_tool_calls", driver.TYPE_INTEGER), col("started_by", vText),
		},
		sel: `SELECT id, task_id, agent, base_commit, provider, repo, peer, state, created_at, queued_at,
			assigned_at, started_at, ended_at, lease_until, exit_code, error, last_seq, model, input_tokens,
			output_tokens, cached_tokens, cost_usd, COALESCE(cost_known, false), turns, tool_calls, failed_tool_calls, started_by FROM runs`,
	},
	{
		Name: "run_events",
		Columns: []duckdb.Column{
			col("run_id", vText), col("seq", vInt), col("happened_at", vTime), col("kind", vText),
			col("from_state", vText), col("to_state", vText), col("peer", vText), col("text", vText),
		},
		sel: `SELECT run_id, seq, happened_at, kind, from_state, to_state, peer, text FROM run_events`,
	},
	{
		Name: "run_changes",
		Columns: []duckdb.Column{
			col("run_id", vText), col("state", vText), col("peer", vText), col("provider", vText), col("agent", vText),
			col("repo", vText), col("base_commit", vText), col("diff_sha256", vText), list("files"), list("commands"),
			list("hosts"), list("refused_hosts"), col("diff_truncated", vBool), col("lists_cut", vBool),
			col("created_at", vTime), col("started_at", vTime), col("ended_at", vTime),
			col("model", vText), col("input_tokens", vInt), col("output_tokens", vInt), col("cached_tokens", vInt),
			col("cost_usd", driver.TYPE_DOUBLE), col("cost_known", vBool), col("turns", driver.TYPE_INTEGER),
			col("tool_calls", driver.TYPE_INTEGER), col("failed_tool_calls", driver.TYPE_INTEGER), col("started_by", vText),
		},
		// A run with no patch (yet) has empty lists, so a count of them is 0, not NULL.
		sel: `SELECT r.id, r.state, r.peer, r.provider, r.agent, r.repo, COALESCE(NULLIF(p.base_commit, ''), r.base_commit),
			COALESCE(p.diff_sha256, ''), COALESCE(p.files, []), COALESCE(p.commands, []), COALESCE(p.hosts, []),
			COALESCE(p.refused_hosts, []), COALESCE(p.diff_truncated, false), COALESCE(p.lists_cut, false),
			r.created_at, r.started_at, r.ended_at, r.model, r.input_tokens, r.output_tokens, r.cached_tokens, r.cost_usd, COALESCE(r.cost_known, false), r.turns,
			r.tool_calls, r.failed_tool_calls, r.started_by
			FROM runs r LEFT JOIN run_patches p ON p.run_id = r.id`,
	},
	{
		Name: "decisions",
		Columns: []duckdb.Column{
			col("id", vText), col("decided_at", vTime), col("caller", vText), col("provider", vText), col("model", vText),
			col("questions_hash", vText), col("state_hash", vText), col("answers", vText), col("latency_ms", vInt),
			col("abstained", vBool), col("calibrated", vBool), col("outcomes", vText), col("outcome_at", vTime),
		},
		sel: `SELECT id, decided_at, caller, provider, model, questions_hash, state_hash, answers, latency_ms, abstained,
			COALESCE(calibrated, false), COALESCE(outcomes, ''), outcome_at FROM decisions`,
	},
}

// Rows streams every row of the view named name, in its columns' order; a nil value is
// NULL. The rows are read as the iterator is pulled, with ctx, and the read stops with
// it.
func (st *Store) Rows(ctx context.Context, name string) (iter.Seq2[[]any, error], error) {
	var v *View
	for i := range Views {
		if Views[i].Name == name {
			v = &Views[i]
		}
	}
	if v == nil {
		return nil, fmt.Errorf("runs: no view %q", name)
	}
	return func(yield func([]any, error) bool) {
		rows, err := st.db.QueryContext(ctx, v.sel)
		if err != nil {
			yield(nil, err)
			return
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			vals := make([]any, len(v.Columns))
			ptrs := make([]any, len(vals))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				yield(nil, err)
				return
			}
			if !yield(vals, nil) {
				return
			}
		}
		if err := rows.Err(); err != nil {
			yield(nil, err)
		}
	}, nil
}

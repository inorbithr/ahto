package task

import (
	"context"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
)

// A short answer (TaskView, atlas/rfc/0020) is cut by the gateway, after the never_share filter
// has judged it (src/protocol/short.go). The store only skips the text such an answer drops and
// adds what each task waits for.

// shortColumns is rowColumns without the long text: the body, the criteria and the evidence.
var shortColumns = strings.NewReplacer("t.body,", "'',", "t.acceptance,", "NULL,", "t.evidence,", "NULL,").Replace(rowColumns)

// columns are the columns a read of view v takes.
func columns(v taskv1.TaskView) string {
	if v == taskv1.TaskView_TASK_VIEW_SHORT {
		return shortColumns
	}
	return rowColumns
}

// waits fills waits_for of every task an answer holds: the open tasks it depends on, by the
// guard ListNext leaves a blocked task out with.
func (st *Store) waits(ctx context.Context, answer proto.Message) error {
	tasks := map[string][]*taskv1.Task{}
	eachTask(answer.ProtoReflect(), func(t *taskv1.Task) { tasks[t.GetId()] = append(tasks[t.GetId()], t) })
	if len(tasks) == 0 {
		return nil
	}
	rows, err := st.db.QueryContext(ctx, `SELECT l.from_id, l.to_id FROM task_links l JOIN tasks d ON d.id = l.to_id
		WHERE l.kind = 'depends_on' AND NOT d.deleted AND d.state NOT IN `+closed+` ORDER BY l.from_id, l.to_id`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var from, to string
		if err := rows.Scan(&from, &to); err != nil {
			return err
		}
		for _, t := range tasks[from] {
			t.WaitsFor = append(t.WaitsFor, to)
		}
	}
	return rows.Err()
}

// waitsFor is waits for the answers that are not put together by one call of the store.
func (s *Server) waitsFor(ctx context.Context, v taskv1.TaskView, answer proto.Message) error {
	if v != taskv1.TaskView_TASK_VIEW_SHORT {
		return nil
	}
	st, err := s.store()
	if err != nil {
		return err
	}
	return st.waits(ctx, answer)
}

// eachTask calls f for every Task in m.
func eachTask(m protoreflect.Message, f func(*taskv1.Task)) {
	if t, ok := m.Interface().(*taskv1.Task); ok {
		f(t)
		return
	}
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case fd.Message() == nil || fd.IsMap():
		case fd.IsList():
			for l, i := v.List(), 0; i < l.Len(); i++ {
				eachTask(l.Get(i).Message(), f)
			}
		default:
			eachTask(v.Message(), f)
		}
		return true
	})
}

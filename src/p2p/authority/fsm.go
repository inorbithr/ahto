package authority

import (
	"io"

	"github.com/hashicorp/raft"

	"github.com/inorbithr/ahto/src/p2p"
)

// FSM applies committed entries to a membership log. Each Raft command is one v2 entry,
// appended through LogV2.Append and its checks; a snapshot is the log in its file form.
type FSM struct{ Log *p2p.LogV2 }

// Apply appends the entry and answers the error of Append, nil for one already held. The
// checks are deterministic, so every voter refuses the same entries.
func (f FSM) Apply(l *raft.Log) any {
	if _, err := f.Log.Append(l.Data); err != nil {
		return err
	}
	return nil
}

// Snapshot captures the log.
func (f FSM) Snapshot() (raft.FSMSnapshot, error) { return fileForm(f.Log.Encode()), nil }

// Restore replaces the log with a snapshot, checked as a log file is checked on load.
func (f FSM) Restore(rc io.ReadCloser) error {
	defer func() { _ = rc.Close() }()
	b, err := io.ReadAll(rc)
	if err != nil {
		return err
	}
	return f.Log.Restore(b)
}

type fileForm []byte

func (b fileForm) Persist(sink raft.SnapshotSink) error {
	if _, err := sink.Write(b); err != nil {
		_ = sink.Cancel()
		return err
	}
	return sink.Close()
}

func (fileForm) Release() {}

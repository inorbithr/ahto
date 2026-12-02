package authority

import (
	"io"

	"github.com/hashicorp/raft"

	"github.com/inorbithr/ahto/src/p2p"
)

// FSM applies committed entries to a membership log. Each Raft command is one v2 entry,
// appended through LogV2.Append and its checks; a snapshot is the log in its file form.
// Once a snapshot is stored, the verified marker records the log it holds, which this node
// checked entry by entry.
type FSM struct {
	Log  *p2p.LogV2
	mark *marker
}

// Apply appends the entry and answers the error of Append, nil for one already held. The
// checks are deterministic, so every voter refuses the same entries.
func (f FSM) Apply(l *raft.Log) any {
	if _, err := f.Log.Append(l.Data); err != nil {
		return err
	}
	return nil
}

// Snapshot captures the log.
func (f FSM) Snapshot() (raft.FSMSnapshot, error) {
	b, t, cp, err := f.Log.EncodeAll()
	if err != nil {
		return nil, err
	}
	return fileForm{b, t, cp, f.mark}, nil
}

// Restore replaces the log with a snapshot, checked as a log file is checked on load.
func (f FSM) Restore(rc io.ReadCloser) error {
	defer func() { _ = rc.Close() }()
	b, err := io.ReadAll(rc)
	if err != nil {
		return err
	}
	return f.Log.Restore(b)
}

type fileForm struct {
	b    []byte
	t    p2p.Trust
	cp   p2p.Checkpoint
	mark *marker
}

// Persist writes the snapshot and, once it is stored, the state checkpoint and the marker.
func (f fileForm) Persist(sink raft.SnapshotSink) error {
	if _, err := sink.Write(f.b); err != nil {
		_ = sink.Cancel()
		return err
	}
	if err := sink.Close(); err != nil {
		return err
	}
	f.mark.writeCheckpoint(f.cp)
	f.mark.write(f.t)
	return nil
}

func (fileForm) Release() {}

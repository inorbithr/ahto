package authority

import (
	"io"
	"log/slog"
	"os"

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
	root *os.Root // the group's dir, where the signed checkpoint is kept; nil keeps none
}

// Apply appends the entry and answers the error of AppendCommitted, nil for one already held.
// The checks are deterministic, so every voter refuses the same entries: the one clock bound
// is Group.commit's, before the entry is proposed, and none is read here, so a voter whose
// clock is slow, or a replay after a restart, takes what the group committed.
func (f FSM) Apply(l *raft.Log) any {
	if _, err := f.Log.AppendCommitted(l.Data); err != nil {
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
	var sc *p2p.Checkpoint
	if f.root != nil {
		sc = readSigned(f.root, slog.Default())
	}
	return fileForm{b, t, cp, f.mark, sc}, nil
}

// Restore replaces the log with a snapshot, checked as a log file is checked on load.
func (f FSM) Restore(rc io.ReadCloser) error {
	defer func() { _ = rc.Close() }()
	b, err := io.ReadAll(rc)
	if err != nil {
		return err
	}
	// A snapshot from the leader carries the signed checkpoint the leader holds, so this node
	// starts from its state instead of replaying every entry, and keeps it for its restarts.
	b, sc := splitSigned(b)
	if sc != nil {
		f.Log.SignedNext(sc)
	}
	if err := f.Log.Restore(b); err != nil {
		return err
	}
	if sc != nil && f.root != nil && f.Log.Started() == int(sc.N) { //nolint:gosec // an entry count
		writeSigned(f.root, *sc)
	}
	return nil
}

type fileForm struct {
	b    []byte
	t    p2p.Trust
	cp   p2p.Checkpoint
	mark *marker
	sc   *p2p.Checkpoint // the signed checkpoint carried after the entries, nil for none
}

// Persist writes the snapshot and, once it is stored, the state checkpoint and the marker.
func (f fileForm) Persist(sink raft.SnapshotSink) error {
	if _, err := sink.Write(withSigned(f.b, f.sc)); err != nil {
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

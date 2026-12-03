package p2p

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/protocol"
)

// SyncTimeout bounds one exchange of membership entries.
const SyncTimeout = 30 * time.Second

// syncLimit is the most one side reads in an exchange.
const syncLimit = 16 << 20

// Proto is the stream protocol name ("members", "authority", "lease") on network.
func Proto(network, name string) protocol.ID {
	return protocol.ID("/ahto/" + network + "/" + name + "/1.0.0")
}

// syncHead opens an exchange: how long the sender's log is and the hash of its last
// entry.
type syncHead struct {
	Len  uint64 `json:"len"`
	Head string `json:"head"`
}

// syncMsg follows the head: entries, then End, then the Result of taking the other
// side's entries in.
type syncMsg struct {
	Entry  *Entry      `json:"entry,omitempty"`
	End    bool        `json:"end,omitempty"`
	Result *syncResult `json:"result,omitempty"`
}

// syncResult is what one side made of the other's entries.
type syncResult struct {
	Added int    `json:"added"`
	Error string `json:"error,omitempty"`
}

// exchange trades membership entries over s, the same on both ends: each side says its
// head, sends what the other lacks and an end mark, appends what it gets, then says how
// many it added. A side that is behind gets everything from the other's last common
// index; equal lengths with different heads send the last entry, so a fork shows on both
// ends. Entries are checked one by one, so a peer cannot add anything the CA did not
// sign. New entries are saved with save before this side confirms, and exchange returns
// once the other side confirmed, so a publisher knows its entries are on the peer's disk;
// an error from the other side comes back as an error here.
func exchange(s network.Stream, l *Log, save func() error) (sent, added int, err error) {
	return exchangeBack(s, l, save, 0)
}

// exchangeBack is exchange with the head announced back entries short of ours, so the
// other side sends from further back. A node that met ErrDiverged uses it to find where
// the other branch parts from ours: any peer, old or new, sends from the entry before the
// announced length, so no peer has to know about the walk. The send decision still uses
// our real head.
func exchangeBack(s network.Stream, l *Log, save func() error, back uint64) (sent, added int, err error) {
	defer func() {
		if err != nil {
			_ = s.Reset()
		} else {
			_ = s.Close()
		}
	}()
	_ = s.SetDeadline(time.Now().Add(SyncTimeout))
	enc := json.NewEncoder(s)
	dec := json.NewDecoder(io.LimitReader(s, syncLimit))

	ourLen, ourHead := l.Head()
	say := syncHead{Len: ourLen, Head: ourHead}
	if back > 0 && ourLen > 1 {
		say.Len = max(ourLen-back, 1)
		say.Head = l.headAt(say.Len)
	}
	if err := enc.Encode(say); err != nil {
		return 0, 0, err
	}
	var their syncHead
	if err := dec.Decode(&their); err != nil {
		return 0, 0, err
	}

	// Send while reading, so neither side blocks on a full stream.
	done := make(chan error, 1)
	var out []Entry
	if ourLen > their.Len || (ourLen == their.Len && ourLen > 0 && ourHead != their.Head) {
		out = l.Since(max(their.Len, 1) - 1)
	}
	go func() {
		for i := range out {
			if err := enc.Encode(syncMsg{Entry: &out[i]}); err != nil {
				done <- err
				return
			}
		}
		done <- enc.Encode(syncMsg{End: true})
	}()

	var rerr error
	for {
		var m syncMsg
		if err := dec.Decode(&m); err != nil {
			return 0, added, errors.Join(err, <-done)
		}
		if m.End {
			break
		}
		if m.Entry == nil || rerr != nil {
			continue
		}
		ok, err := l.Append(*m.Entry)
		if err != nil {
			rerr = err // keep reading to the end mark, then say why
		} else if ok {
			added++
		}
	}
	if err := <-done; err != nil {
		return 0, added, err
	}
	if save != nil {
		if err := save(); err != nil {
			rerr = errors.Join(rerr, fmt.Errorf("saving the log: %w", err))
		}
	}
	res := syncResult{Added: added}
	if rerr != nil {
		res.Error = rerr.Error()
	}
	if err := enc.Encode(syncMsg{Result: &res}); err != nil {
		return len(out), added, errors.Join(rerr, err)
	}
	_ = s.CloseWrite()
	var m syncMsg
	if err := dec.Decode(&m); err != nil || m.Result == nil {
		return len(out), added, errors.Join(rerr, fmt.Errorf("no result from the peer: %w", err))
	}
	if m.Result.Error != "" {
		rerr = errors.Join(rerr, fmt.Errorf("the peer refused our entries: %s", m.Result.Error))
	}
	return len(out), added, rerr
}

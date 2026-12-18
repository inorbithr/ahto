package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	ucli "github.com/urfave/cli/v3"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/p2p"
)

// p2pPhoneDialCommand is the hidden `ahto p2p phone-dial`: a stand-in for the paired phone, so a
// live check can drive the phone stream of a real gateway (the terminals it opens and releases,
// the language it sends) without the app. It is the phone's client of RFC 0052 (p2p.DialPhone)
// on a node of its own that only dials out.
func p2pPhoneDialCommand(network *ucli.StringFlag) *ucli.Command {
	return &ucli.Command{
		Name:        "phone-dial",
		Usage:       "for tests: act as the paired phone against a gateway's phone stream",
		Description: "Hidden, for live checks. With --new-key it only writes the stand-in's key (0600) and prints its peer ID, to admit and pair first. Otherwise it dials --node with that key, sends --language, opens each --open terminal, prints one JSON line per received frame (kind, terminal id, request id, seq, byte count, end; never the terminal data), and after --for it closes what it opened and exits 0. A dial the gateway refuses (not a member, not paired) exits non-zero.",
		Hidden:      true,
		Flags: []ucli.Flag{network,
			&ucli.StringFlag{Name: "node", Usage: "the gateway node's multiaddr, ending in /p2p/<peer id>"},
			&ucli.StringFlag{Name: "key", Usage: "the stand-in's libp2p key file", Required: true},
			&ucli.BoolFlag{Name: "new-key", Usage: "write the key (mode 0600), print the peer ID and exit"},
			&ucli.StringFlag{Name: "language", Usage: "the phone's language tag, such as pt-BR"},
			&ucli.StringFlag{Name: "install-id", Value: "phone-dial", Usage: "the install id sent in the hello"},
			&ucli.StringSliceFlag{Name: "open", Usage: "a shared terminal id to open; repeat for several"},
			&ucli.DurationFlag{Name: "for", Value: 3 * time.Second, Usage: "how long to read frames"},
		},
		Action: p2pPhoneDial,
	}
}

// phoneLine is one printed frame. Data is never printed, only its length.
type phoneLine struct {
	Kind       string `json:"kind"`
	TerminalID string `json:"terminal_id,omitempty"`
	RequestID  string `json:"request_id,omitempty"`
	Seq        uint64 `json:"seq,omitempty"`
	Bytes      int    `json:"bytes,omitempty"`
	Snapshot   bool   `json:"snapshot,omitempty"`
	End        string `json:"end,omitempty"`
	Items      int    `json:"items,omitempty"`
	Terminals  int    `json:"terminals,omitempty"`
}

func describePhoneFrame(f *p2pv1.PhoneFrame) phoneLine {
	switch b := f.GetBody().(type) {
	case *p2pv1.PhoneFrame_Hello:
		return phoneLine{Kind: "hello"}
	case *p2pv1.PhoneFrame_Items:
		return phoneLine{Kind: "items", Seq: b.Items.GetSeq(), Items: len(b.Items.GetUpserts())}
	case *p2pv1.PhoneFrame_Terminals:
		return phoneLine{Kind: "terminals", Terminals: len(b.Terminals.GetTerminals())}
	case *p2pv1.PhoneFrame_TerminalFrame:
		t := b.TerminalFrame
		l := phoneLine{Kind: "terminal_frame", TerminalID: t.GetTerminalId(), RequestID: t.GetRequestId(), Seq: t.GetSeq(),
			Bytes: len(t.GetData()), Snapshot: t.GetSnapshot()}
		if e := t.GetEnd(); e != p2pv1.TerminalEnd_TERMINAL_END_UNSPECIFIED {
			l.End = e.String()
		}
		return l
	case *p2pv1.PhoneFrame_Agents:
		return phoneLine{Kind: "agents"}
	case *p2pv1.PhoneFrame_Status:
		return phoneLine{Kind: "status"}
	case *p2pv1.PhoneFrame_Detail:
		return phoneLine{Kind: "detail"}
	case *p2pv1.PhoneFrame_Result:
		return phoneLine{Kind: "result"}
	case *p2pv1.PhoneFrame_Ping:
		return phoneLine{Kind: "ping"}
	}
	return phoneLine{Kind: "other"}
}

func p2pPhoneDial(ctx context.Context, cmd *ucli.Command) error {
	s, n, err := p2pNetwork(ctx, cmd)
	if err != nil {
		return err
	}
	keyPath := cmd.String("key")
	if cmd.Bool("new-key") {
		_, pid, err := p2p.LoadKey(keyPath, true)
		if err == nil {
			_, err = fmt.Fprintf(cmd.Root().Writer, "peer id: %s\nkey: %s\n", pid, keyPath)
		}
		return err
	}
	ai, err := peer.AddrInfoFromString(cmd.String("node"))
	if err != nil || len(ai.Addrs) == 0 {
		return errors.New("phone-dial needs --node, a multiaddr ending in /p2p/<peer id>")
	}
	// The stand-in is a client node on the --key identity: it holds the network's log from the
	// settings (a member that joined, or an admitted peer), dials out only, and starts from --node.
	s.Mode, s.Listen = p2p.ModeClient, nil
	n.KeyFile, n.Bootstrap = keyPath, []string{cmd.String("node")}
	s.Networks = []p2p.Network{n}
	s.SetDefaults()
	if err := s.Validate(); err != nil {
		return err
	}
	nd, err := p2p.New(s, s.Networks[0])
	if err != nil {
		return err
	}
	defer func() { _ = nd.Close() }()
	dctx, cancel := context.WithTimeout(ctx, p2p.DialTimeout)
	defer cancel()
	if err := nd.Start(dctx); err != nil {
		return fmt.Errorf("phone-dial: not reachable as a member of %s: %w", n.ID, err)
	}
	sess, err := p2p.DialPhone(dctx, nd.Host(), n.ID, *ai, cmd.String("install-id"), 0, p2p.DialPhoneOpts{Language: cmd.String("language")})
	if err != nil {
		return fmt.Errorf("phone-dial: the gateway did not open the phone stream (is this key admitted and paired?): %w", err)
	}
	defer func() { _ = sess.Close() }()
	return runPhoneDial(ctx, sess, cmd.StringSlice("open"), cmd.Duration("for"), cmd.Root().Writer)
}

// runPhoneDial opens the terminals, prints each frame for d, then closes every view it opened.
func runPhoneDial(ctx context.Context, sess *p2p.PhoneSession, open []string, d time.Duration, w io.Writer) error {
	enc := json.NewEncoder(w)
	for _, id := range open {
		if err := sess.OpenTerminal(id); err != nil {
			return err
		}
	}
	rctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	var mu sync.Mutex
	var reqs []string                // the request ids of the views that are open
	context.AfterFunc(rctx, func() { // time is up: release what was opened, which also ends the Recv that waits
		mu.Lock()
		defer mu.Unlock()
		for _, r := range reqs {
			_ = sess.CloseTerminal(r)
		}
		_ = sess.Close()
	})
	for {
		f, err := sess.Recv()
		if err != nil {
			if rctx.Err() != nil {
				break
			}
			return fmt.Errorf("phone-dial: the stream ended: %w", err)
		}
		l := describePhoneFrame(f)
		if l.Kind == "terminal_frame" && l.RequestID != "" && l.End == "" {
			mu.Lock()
			if !slices.Contains(reqs, l.RequestID) {
				reqs = append(reqs, l.RequestID)
			}
			mu.Unlock()
		}
		if err := enc.Encode(l); err != nil {
			return err
		}
	}
	return nil
}

package cli

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	ucli "github.com/urfave/cli/v3"
	"google.golang.org/protobuf/proto"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/nodestats"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/perf"
)

// NodeCommand returns the "node" command group: what this node reports about itself
// (RFC 0037).
func NodeCommand() *ucli.Command {
	return &ucli.Command{
		Name:     "node",
		Category: "Gateway",
		Usage:    "what this node reports about itself",
		Commands: []*ucli.Command{nodeStatsCommand()},
	}
}

func nodeStatsCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "stats",
		Usage: "print one signed snapshot of the CPU, memory and disk the running node uses",
		Description: "Asks the gateway on this machine for GetNodeStats, checks the signature it answers, " +
			"and prints the figures. A field the OS cannot measure is printed as not measured. With " +
			"sign-in on, it signs in as this node's owner first, like `ahto ui`. --json prints the " +
			"signed document, which `ahto node stats verify` checks.",
		Flags: []ucli.Flag{
			listenFlag,
			&ucli.DurationFlag{Name: "window", Value: nodestats.DefaultWindow * time.Second,
				Usage: fmt.Sprintf("how long to measure CPU use over, in whole seconds from %ds to %ds", nodestats.MinWindow, nodestats.MaxWindow)},
			&ucli.BoolFlag{Name: "json", Usage: "print the signed document instead of the table"},
		},
		Commands: []*ucli.Command{nodeStatsVerifyCommand()},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			w := cmd.Duration("window")
			if w%time.Second != 0 || w < nodestats.MinWindow*time.Second || w > nodestats.MaxWindow*time.Second {
				return fmt.Errorf("node stats: --window %s: give whole seconds from %ds to %ds", w, nodestats.MinWindow, nodestats.MaxWindow)
			}
			d, err := fetchNodeStats(ctx, cmd, int(w/time.Second))
			if err != nil {
				return err
			}
			body, err := nodestats.Verify(d) // the gateway's answer is checked like any file
			if err != nil {
				return err
			}
			out := cmd.Writer
			if cmd.Bool("json") {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(d)
			}
			return printNodeStats(out, d, body)
		},
	}
}

func nodeStatsVerifyCommand() *ucli.Command {
	return &ucli.Command{
		Name:      "verify",
		Usage:     "check a signed node stats document",
		ArgsUsage: "<file|->",
		Description: "Checks the schema, the domain and the signature over the body, and prints the " +
			"network's fingerprint and the peer ID of the key that signed. A signature proves the body " +
			"is unchanged since that key signed it, not whose key it is or that the figures are honest: " +
			"--fingerprint also refuses a document from another network. When the gateway on this machine " +
			"(--listen) runs that network, it also asks the membership log whether the key was a live " +
			"member at measured_at, and refuses a key that was not. With no gateway reachable it prints " +
			"that membership was not checked.",
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "fingerprint", Usage: "refuse the document unless it names this network's fingerprint (the invite and membership one `ahto p2p network` prints as fingerprint, not the sign-in fingerprint)"},
			listenFlag,
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			if cmd.Args().Len() != 1 {
				return errors.New("node stats verify: give one file, or - for standard input")
			}
			d, err := readNodeStats(cmd.Args().First(), cmd.Reader)
			if err != nil {
				return err
			}
			body, err := nodestats.Verify(d)
			if err != nil {
				return err
			}
			if want := strings.ToLower(strings.TrimSpace(cmd.String("fingerprint"))); want != "" && d.Fingerprint != want {
				return fmt.Errorf("node stats verify: the document names network %s, not %s", orNone(d.Fingerprint), want)
			}
			key, _ := hex.DecodeString(d.Key) // Verify decoded it already
			peerID := keyPeer(key)
			member, err := checkMembership(ctx, cmd, d, key, body.MeasuredAt)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.Writer, "signature:   ok\nfingerprint: %s\npeer:        %s\nmeasured_at: %s\nmembership:  %s\n",
				orNone(d.Fingerprint), peerID, body.MeasuredAt, member)
			return err
		},
	}
}

// fetchNodeStats asks the gateway for a snapshot: over loopback with no session, which a
// gateway without sign-in answers, then as the owner if it asks for one.
func fetchNodeStats(ctx context.Context, cmd *ucli.Command, window int) (*nodestats.Document, error) {
	base, err := gatewayBase(ctx, cmd)
	if err != nil {
		return nil, err
	}
	var res debugv1.GetNodeStatsResponse
	if err := getAsOwner(ctx, base, "/v1/debug/node/stats?window_seconds="+strconv.Itoa(window), &res); err != nil {
		return nil, err
	}
	return &nodestats.Document{Schema: res.GetSchema(), Body: res.GetBody(), Fingerprint: res.GetFingerprint(),
		Key: res.GetKey(), Signature: res.GetSignature()}, nil
}

// getAsOwner GETs path from the gateway at base into out: over loopback with no session,
// which a gateway without sign-in answers, then as the owner if it asks for one.
func getAsOwner(ctx context.Context, base, path string, out proto.Message) error {
	_, err := callProto(ctx, http.MethodGet, base+path, "", nil, out)
	if ge := (*identity.StatusError)(nil); errors.As(err, &ge) && ge.Status == http.StatusUnauthorized {
		session, serr := ownerSession(ctx, base)
		if serr != nil {
			return serr
		}
		_, err = callProto(ctx, http.MethodGet, base+path, session, nil, out)
	}
	return err
}

// checkMembership asks the running gateway's membership log whether the key that signed d
// was a live member of d's network at measuredAt (RFC 0037). It returns the line to print.
// It refuses only on an answer from the log: a key it never named, or one revoked or
// expired by then. A gateway that is not reachable, does not run the network, or cannot
// answer leaves the key unchecked, and the line says so.
func checkMembership(ctx context.Context, cmd *ucli.Command, d *nodestats.Document, key []byte, measuredAt string) (string, error) {
	notChecked := func(why string) (string, error) { return "not checked (" + why + ")", nil }
	if d.Fingerprint == "" || len(key) != 33 || key[0] != p2p.KeyEd25519 {
		return notChecked("the document names no network, or its key is not an ed25519 key")
	}
	at, err := time.Parse(time.RFC3339, measuredAt)
	if err != nil {
		return notChecked("measured_at is not a time")
	}
	base, err := gatewayBase(ctx, cmd)
	if err != nil {
		return notChecked(err.Error())
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var nets p2pv1.ListNetworksResponse
	if err := getAsOwner(ctx, base, "/v1/p2p/networks", &nets); err != nil {
		if ge := (*identity.StatusError)(nil); errors.As(err, &ge) {
			return notChecked("the node answered: " + ge.Message)
		}
		return notChecked("no node reachable at " + strings.TrimPrefix(base, "http://"))
	}
	var network string
	for _, n := range nets.GetNetworks() {
		if n.GetFingerprint() == d.Fingerprint {
			network = n.GetId()
		}
	}
	if network == "" {
		return notChecked("the node at " + strings.TrimPrefix(base, "http://") + " is not in this network")
	}
	id := keyPeer(key)
	var res p2pv1.GetMemberAtResponse
	path := "/v1/p2p/networks/" + url.PathEscape(network) + "/members/" + url.PathEscape(id) + "/at?at=" + url.QueryEscape(at.UTC().Format(time.RFC3339))
	if err := getAsOwner(ctx, base, path, &res); err != nil {
		return notChecked("the node could not say: " + err.Error())
	}
	switch {
	case !res.GetFound():
		return "", fmt.Errorf("node stats verify: peer %s was not a member of network %s at %s", id, network, measuredAt)
	case res.GetRevoked():
		return "", fmt.Errorf("node stats verify: peer %s was revoked from network %s by %s", id, network, measuredAt)
	case !res.GetLive():
		return "", fmt.Errorf("node stats verify: peer %s was not a live member of network %s at %s (its admission had expired)", id, network, measuredAt)
	}
	return "live member of " + network + " at measured_at", nil
}

// readNodeStats reads a document from a file, or from r for "-".
func readNodeStats(name string, r io.Reader) (*nodestats.Document, error) {
	var b []byte
	var err error
	if name == "-" {
		b, err = io.ReadAll(io.LimitReader(r, 1<<20))
	} else {
		b, err = os.ReadFile(name) //nolint:gosec // the operator names the file to check
	}
	if err != nil {
		return nil, err
	}
	var d nodestats.Document
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, fmt.Errorf("node stats verify: not a JSON document: %w", err)
	}
	return &d, nil
}

// keyPeer is the peer ID of an ed25519 key in the log's typed form; other key types have
// none.
func keyPeer(key []byte) string {
	if len(key) == 33 && key[0] == p2p.KeyEd25519 {
		return p2p.KeyID(key[1:]).String()
	}
	return "none (not an ed25519 key)"
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// printNodeStats prints a checked snapshot as a table; a field left out is not measured.
func printNodeStats(w io.Writer, d *nodestats.Document, b *nodestats.Body) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	row := func(k, v string) { _, _ = fmt.Fprintf(tw, "%s\t%s\n", k, v) }
	bytesRow := func(k string, n *uint64) {
		if n == nil {
			row(k, "not measured")
			return
		}
		row(k, perf.ByteSize(*n))
	}
	float := func(k string, f *float64, unit string) {
		if f == nil {
			row(k, "not measured")
			return
		}
		row(k, strconv.FormatFloat(*f, 'f', 2, 64)+unit)
	}
	row("measured at", b.MeasuredAt)
	row("window", strconv.Itoa(b.WindowSeconds)+"s")
	row("build", strings.TrimSpace(fmt.Sprintf("%s %s", orNone(b.Build.Version), b.Build.Commit)))
	row("go", fmt.Sprintf("%s %s/%s", b.Build.GoVersion, b.Build.OS, b.Build.Arch))
	row("started at", orNone(b.Build.StartedAt))
	row("cpu logical", strconv.Itoa(b.CPU.Logical))
	float("cpu process", b.CPU.ProcessSeconds, " s")
	float("cpu over window", b.CPU.ProcessCores, " cores")
	float("load 1m", b.CPU.Load1m, "")
	bytesRow("memory go", &b.Memory.GoBytes)
	bytesRow("memory heap live", &b.Memory.HeapLiveBytes)
	bytesRow("memory peak rss", b.Memory.PeakRSSBytes)
	bytesRow("machine memory", b.Memory.MachineBytes)
	bytesRow("machine available", b.Memory.MachineAvailableBytes)
	for _, s := range nodestats.Stores {
		switch n, ok := b.Disk.Stores[s]; {
		case ok:
			row("disk "+s, perf.ByteSize(uint64(max(n, 0))))
		case slices.Contains(b.Disk.TimedOut, s):
			row("disk "+s, "timed out")
		default:
			row("disk "+s, "not measured")
		}
	}
	bytesRow("filesystem", b.Disk.FilesystemBytes)
	bytesRow("filesystem free", b.Disk.FilesystemFreeB)
	if in := b.Ingest; in != nil {
		for _, r := range slices.Sorted(maps.Keys(in.Routes)) {
			c := in.Routes[r]
			row("ingest "+r, fmt.Sprintf("%d accepted (%d shared token, %d sender token), %d unauthorized, %d failed", c.Accepted, c.AcceptedShared, c.AcceptedSender, c.Unauthorized, c.Failed))
		}
		row("ingest 401 last minute", fmt.Sprintf("%d (alert above %d, alerting: %t)", in.Unauthorized1m, in.AlertPerMinute, in.Alerting))
	}
	row("fingerprint", orNone(d.Fingerprint))
	row("signature", "ok")
	return tw.Flush()
}

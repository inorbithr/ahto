package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	ucli "github.com/urfave/cli/v3"
	"google.golang.org/grpc/codes"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/p2p/authority"
	"github.com/inorbithr/ahto/src/p2p/invite"
	"github.com/inorbithr/ahto/src/ui"
)

// The membership commands (atlas/rfc/0008, chunk 2). The CA key stays on the admin's
// machine: ca init, admit and revoke sign entries into the local log file, publish hands
// the file to the bootstrap peers, and every node passes it on.

var caKeyFlag = &ucli.StringFlag{Name: "ca-key", Usage: "the CA key file (default: <id>.ca.key in p2p.dir)"}

func p2pCACommand(network ucli.Flag) *ucli.Command {
	return &ucli.Command{
		Name:  "ca",
		Usage: "the network's CA key, which signs the membership log",
		Commands: []*ucli.Command{{
			Name:  "init",
			Usage: "make the CA key and the membership log's first entry",
			Description: "Once per network. It prints the ca line for every node's config. For an authority " +
				"member it also writes the founding log, with this node as the one guardian. Recovery needs " +
				"more (RFC 0014): a set that survives one lost and one compromised guardian, 3 of 4 at least, " +
				"and a rehearsal under it. --wait then waits, at the running gateway, until both hold.",
			Flags: []ucli.Flag{
				network, caKeyFlag, listenFlag,
				&ucli.BoolFlag{Name: "wait", Usage: "after founding, wait at the running gateway until the guardians can recover the network"},
			},
			Action: p2pCAInit,
		}, {
			Name:  "checkpoint",
			Usage: "append a CA-signed checkpoint to the membership log now",
			Description: "A node with no marker starts from it instead of replaying the log (RFC 0014). By " +
				"default it asks the running gateway, as this node's owner, which signs with the CA key it " +
				"holds: run the gateway with authority.checkpoint_every set, on the machine that holds the " +
				"CA key. To keep the key off every gateway: --draft prints an unsigned checkpoint from the " +
				"gateway, --sign FILE signs it on the offline CA machine with the key file and no gateway, " +
				"and --submit FILE hands the signed entry to the gateway. FILE - is standard input. A " +
				"draft goes stale once another entry lands; take a new one.",
			Flags: []ucli.Flag{
				network, caKeyFlag, listenFlag,
				&ucli.BoolFlag{Name: "draft", Usage: "print an unsigned checkpoint draft (base64), to sign offline"},
				&ucli.StringFlag{Name: "sign", Usage: "sign the draft in `FILE` with the CA key, offline, and print the signed entry"},
				&ucli.StringFlag{Name: "submit", Usage: "hand the signed entry in `FILE` to the gateway"},
			},
			Action: p2pCACheckpoint,
		}, {
			Name:  "rekey",
			Usage: "replace the CA key by a guardian quorum, after the old one leaked or is lost",
			Description: "RFC 0014. With --new-key FILE alone it makes the new CA key (or reads it) and opens a " +
				"rekey request at the running gateway, as this node's admin. A guardian needs no admin: with " +
				"--guardian-key FILE and --new-key it opens the request, and with --guardian-key alone it " +
				"signs the open one, each as an entry it signs offline with its own key and the gateway " +
				"checks against the guardians in force, with no session, so a leaked CA key or an admin " +
				"cannot stop it. The log must already hold minimum reader 4, which an admin's first open " +
				"writes. Then --prove has the new key show it holds its private half, also with no " +
				"session, and the rekey completes once enough guardians and the proof are in. It voids " +
				"every session opened before. --redelegate then has the new key delegate the admin keys " +
				"again (this node's, and each --admin), because the rekey ends every delegation, which " +
				"takes an admin session. The new key signs offline, with no gateway. With no flag it " +
				"prints the rekey's state.",
			Flags: []ucli.Flag{
				network, listenFlag,
				&ucli.StringFlag{Name: "new-key", Usage: "the new CA key `FILE`, made if it does not exist"},
				&ucli.StringFlag{Name: "guardian-key", Usage: "a guardian's key `FILE`: open the rekey with --new-key, or sign the open one, with no admin session"},
				&ucli.BoolFlag{Name: "prove", Usage: "have the new key prove it holds its private half, which completes the rekey once the guardians have signed"},
				&ucli.BoolFlag{Name: "redelegate", Usage: "have the new key delegate this node's admin key and each --admin again"},
				&ucli.StringSliceFlag{Name: "admin", Usage: "an admin key to delegate again: 64 hex digits or an ed25519 peer ID; repeat for several"},
			},
			Action: p2pCARekey,
		}},
	}
}

// p2pCARekey is `ahto p2p ca rekey`: open the request (as an admin, or as a guardian with
// its own key), sign it as a guardian, prove the new key, delegate the admins again, or show
// where the rekey is.
func p2pCARekey(ctx context.Context, cmd *ucli.Command) error {
	prove, redelegate := cmd.Bool("prove"), cmd.Bool("redelegate")
	file, gfile := cmd.String("new-key"), cmd.String("guardian-key")
	switch {
	case prove && redelegate:
		return errors.New("p2p ca rekey: give one of --prove and --redelegate")
	case (prove || redelegate) && file == "":
		return errors.New("p2p ca rekey: --prove and --redelegate need --new-key")
	case cmd.IsSet("admin") && !redelegate:
		return errors.New("p2p ca rekey: --admin is for --redelegate")
	case gfile != "" && (prove || redelegate):
		return errors.New("p2p ca rekey: --guardian-key opens or signs a rekey, not --prove or --redelegate")
	}
	base, err := gatewayBase(ctx, cmd)
	if err != nil {
		return err
	}
	// A guardian's step, and the new key's proof, are signed entries the log checks: no session.
	gw := gwSession{base: base}
	if gfile == "" && !prove {
		if gw, err = openGateway(ctx, cmd); err != nil {
			return err
		}
	}
	var res identityv1.RekeyCAResponse
	switch {
	case prove:
		err = rekeyProve(ctx, cmd, gw, file, &res)
	case redelegate:
		err = rekeyRedelegate(ctx, cmd, gw, file, &res)
	case gfile != "":
		err = rekeyGuardian(ctx, cmd, gw, gfile, file, &res)
	case file != "":
		_, pub, kerr := loadSigner(file, true)
		if kerr != nil {
			return kerr
		}
		err = gw.call(ctx, http.MethodPost, rekeyPath, &identityv1.RekeyCARequest{NewCa: pub}, &res)
	default:
		err = gw.call(ctx, http.MethodPost, rekeyPath, &identityv1.RekeyCARequest{}, &res)
	}
	if err != nil {
		if len(res.GetCa()) > 0 && errors.Is(err, ctx.Err()) { // landed, then the wait was stopped
			_ = printRekey(cmd.Writer, &res)
		}
		return err
	}
	return printRekey(cmd.Writer, &res)
}

const rekeyPath = "/v1/identity/ca/rekey"

// loadSigner is the Ed25519 key in a key file, made if create, and its tagged public half as
// the log holds it.
func loadSigner(file string, create bool) (ed25519.PrivateKey, []byte, error) {
	k, _, err := p2p.LoadEd25519(file, create)
	if err != nil {
		return nil, nil, err
	}
	pub, err := p2p.KeyV2(k)
	return k, pub, err
}

// rekeyOffline asks the gateway for a draft that key signs, signs it with no gateway, and
// hands the signed entry back. It is the draft, sign and submit steps of every offline
// entry, a checkpoint's (p2pCASignCheckpoint) and each rekey step's.
func rekeyOffline(ctx context.Context, cmd *ucli.Command, gw gwSession, key ed25519.PrivateKey, req *identityv1.RekeyCARequest, res *identityv1.RekeyCAResponse) error {
	_, n, err := p2pNetwork(ctx, cmd)
	if err != nil {
		return err
	}
	if req.Signer, err = p2p.KeyV2(key); err != nil {
		return err
	}
	req.Draft = true
	if err := gw.call(ctx, http.MethodPost, rekeyPath, req, res); err != nil {
		return err
	}
	raw, err := p2p.SignOffline(n.ID, key, res.GetDraft())
	if err != nil {
		return err
	}
	return gw.call(ctx, http.MethodPost, rekeyPath, &identityv1.RekeyCARequest{Signed: raw}, res)
}

// openRekeyOf is the open rekey request, as key may read it: a status call naming key.
func openRekeyOf(ctx context.Context, gw gwSession, key ed25519.PrivateKey, res *identityv1.RekeyCAResponse) (*identityv1.QuorumRequest, error) {
	pub, err := p2p.KeyV2(key)
	if err != nil {
		return nil, err
	}
	if err := gw.call(ctx, http.MethodPost, rekeyPath, &identityv1.RekeyCARequest{Draft: true, Signer: pub}, res); err != nil {
		return nil, err
	}
	open := res.GetRequest()
	if open == nil || open.GetState() != identityv1.QuorumRequest_STATE_OPEN {
		return nil, errors.New("p2p ca rekey: no rekey is open; a guardian opens one with --guardian-key and --new-key")
	}
	return open, nil
}

// rekeyGuardian is a guardian's step with its own key: with --new-key it opens a rekey for
// that key, and without it signs the open one after saying what it replaces.
func rekeyGuardian(ctx context.Context, cmd *ucli.Command, gw gwSession, gfile, nfile string, res *identityv1.RekeyCAResponse) error {
	key, _, err := loadSigner(gfile, false)
	if err != nil {
		return err
	}
	if nfile != "" {
		_, pub, err := loadSigner(nfile, true)
		if err != nil {
			return err
		}
		return rekeyOffline(ctx, cmd, gw, key, &identityv1.RekeyCARequest{NewCa: pub}, res)
	}
	open, err := openRekeyOf(ctx, gw, key, res)
	if err != nil {
		return err
	}
	q, network, err := p2p.ParseQuorum(open.GetPayload())
	if err != nil {
		return err
	}
	if q.Kind != p2p.KindRekey || hex.EncodeToString(q.ID[:]) != open.GetId() {
		return errors.New("p2p ca rekey: the open request is not a rekey")
	}
	if err := describeQuorum(cmd.ErrWriter, q, network); err != nil {
		return err
	}
	return rekeyOffline(ctx, cmd, gw, key, &identityv1.RekeyCARequest{Signature: ed25519.Sign(key, open.GetPayload())}, res)
}

// rekeyProve signs the open request's payload with the new key and commits the proof. The new
// key's own signature is the authority, so it needs no session.
func rekeyProve(ctx context.Context, cmd *ucli.Command, gw gwSession, file string, res *identityv1.RekeyCAResponse) error {
	key, pub, err := loadSigner(file, false)
	if err != nil {
		return err
	}
	open, err := openRekeyOf(ctx, gw, key, res)
	if err != nil {
		return err
	}
	q, _, err := p2p.ParseQuorum(open.GetPayload())
	if err != nil {
		return err
	}
	if q.Kind != p2p.KindRekey || !bytes.Equal(q.Keys, pub) {
		return errors.New("p2p ca rekey: the open rekey is for another key than --new-key")
	}
	sum := sha256.Sum256(open.GetPayload())
	err = rekeyOffline(ctx, cmd, gw, key, &identityv1.RekeyCARequest{Proof: ed25519.Sign(key, sum[:])}, res)
	if err == nil && bytes.Equal(res.GetCa(), pub) {
		// A session made in the second the rekey landed is void with it; let that second pass.
		err = rekeyLanded(ctx, res)
	}
	return err
}

// rekeyLanded is the wait after the rekey in res landed. If ctx stops it, the error says the CA
// was rekeyed and only the wait was stopped, so a rekey that succeeded does not look failed.
func rekeyLanded(ctx context.Context, res *identityv1.RekeyCAResponse) error {
	if err := rekeyLand(ctx); err != nil {
		return fmt.Errorf("p2p ca rekey: the CA was rekeyed at entry %d; only the wait before a new sign-in was stopped: %w", res.GetRekeyAt(), err)
	}
	return nil
}

// rekeyLand waits out the second a rekey takes to land, and stops with ctx.
// It is tick.Sleep's twin: cli is outside src/, so Go's internal rule blocks the import (atlas ADR 0042).
func rekeyLand(ctx context.Context) error {
	t := time.NewTimer(time.Second)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// rekeyRedelegate has the new key delegate this node's admin key and each --admin, one
// signed entry each.
func rekeyRedelegate(ctx context.Context, cmd *ucli.Command, gw gwSession, file string, res *identityv1.RekeyCAResponse) error {
	key, _, err := loadSigner(file, false)
	if err != nil {
		return err
	}
	s, n, err := p2pNetwork(ctx, cmd)
	if err != nil {
		return err
	}
	_, self, err := loadSigner(s.KeyPath(n), false)
	if err != nil {
		return err
	}
	admins := [][]byte{self}
	for _, a := range cmd.StringSlice("admin") {
		k, err := parseGuardianKey(a)
		if err != nil {
			return err
		}
		if t := p2p.TagEd25519(k); !slices.ContainsFunc(admins, func(x []byte) bool { return bytes.Equal(x, t) }) {
			admins = append(admins, t)
		}
	}
	for _, a := range admins {
		if err := rekeyOffline(ctx, cmd, gw, key, &identityv1.RekeyCARequest{Delegate: a}, res); err != nil {
			return err
		}
	}
	return nil
}

// printRekey says where the rekey is: the CA in force, then the open request.
func printRekey(w io.Writer, r *identityv1.RekeyCAResponse) error {
	if _, err := fmt.Fprintf(w, "ca in force: ed25519:%s (rekeyed at entry %d)\nlog: %d entries\n",
		base64.StdEncoding.EncodeToString(bytes.TrimPrefix(r.GetCa(), []byte{p2p.KeyEd25519})), r.GetRekeyAt(), r.GetEntries()); err != nil {
		return err
	}
	if q := r.GetRequest(); q != nil {
		if _, err := fmt.Fprintf(w, "rekey request %s: %s, %d of %d guardians signed, new key proved: %t\n",
			q.GetId(), stateText(q), len(q.GetSigners()), q.GetThreshold(), q.GetProved()); err != nil {
			return err
		}
	}
	for _, k := range r.GetFormerAdmins() {
		if _, err := fmt.Fprintf(w, "ended admin key: %x\n", k); err != nil {
			return err
		}
	}
	return nil
}

// p2pCACheckpoint is `ahto p2p ca checkpoint`: one of the three offline steps, or, with no
// flag, a checkpoint the gateway signs with the CA key it holds.
func p2pCACheckpoint(ctx context.Context, cmd *ucli.Command) error {
	if cmd.Bool("draft") && (cmd.String("sign") != "" || cmd.String("submit") != "") || cmd.String("sign") != "" && cmd.String("submit") != "" {
		return errors.New("p2p ca checkpoint: give one of --draft, --sign and --submit")
	}
	if f := cmd.String("sign"); f != "" {
		return p2pCASignCheckpoint(ctx, cmd, f)
	}
	req := &identityv1.CheckpointLogRequest{Draft: cmd.Bool("draft")}
	if f := cmd.String("submit"); f != "" {
		b, err := readBase64(cmd, f)
		if err != nil {
			return err
		}
		req.Signed = b
	}
	gw, err := openGateway(ctx, cmd)
	if err != nil {
		return err
	}
	var res identityv1.CheckpointLogResponse
	if err := gw.call(ctx, http.MethodPost, "/v1/identity/checkpoint", req, &res); err != nil {
		return err
	}
	if req.Draft {
		_, err = fmt.Fprintln(cmd.Writer, base64.StdEncoding.EncodeToString(res.GetDraft()))
		return err
	}
	_, err = fmt.Fprintf(cmd.Writer, "checkpoint committed; the log holds %d entries\n", res.GetEntries())
	return err
}

// p2pCASignCheckpoint signs the draft in file with the CA key file, on this machine and with
// no gateway, and prints the signed entry. It signs a checkpoint draft for that key and
// nothing else.
func p2pCASignCheckpoint(ctx context.Context, cmd *ucli.Command, file string) error {
	s, n, err := p2pNetwork(ctx, cmd)
	if err != nil {
		return err
	}
	draft, err := readBase64(cmd, file)
	if err != nil {
		return err
	}
	signer, _, err := loadSigner(caKeyPath(cmd, s, n), false)
	if err != nil {
		return err
	}
	raw, err := p2p.SignOffline(n.ID, signer, draft)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(cmd.Writer, base64.StdEncoding.EncodeToString(raw))
	return err
}

// readBase64 reads a base64 file, or standard input for "-".
func readBase64(cmd *ucli.Command, file string) ([]byte, error) {
	var b []byte
	var err error
	if file == "-" {
		b, err = io.ReadAll(cmd.Root().Reader)
	} else {
		b, err = os.ReadFile(file)
	}
	if err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
}

func p2pAdmitCommand(network ucli.Flag) *ucli.Command {
	return &ucli.Command{
		Name:        "admit",
		Usage:       "sign a peer into the membership log, or change it",
		Description: "A change can set its name, roles or expiry. --self admits this machine's own node, which a network made before 0.2.11 may lack.",
		ArgsUsage:   "<peer id>",
		Flags: []ucli.Flag{
			network, caKeyFlag,
			&ucli.BoolFlag{Name: "self", Usage: "admit this machine's own node as a member; takes no peer id, and changes nothing when the log names the node already"},
			&ucli.StringFlag{Name: "name", Usage: "a label for logs and status"},
			&ucli.StringSliceFlag{Name: "role", Usage: "member, bootstrap, relay or client; repeat for several (default member)"},
			&ucli.StringFlag{Name: "invite", Usage: "the invite id `ahto p2p join` printed: it spends the invite, and the log refuses a second peer under it"},
			&ucli.DurationFlag{Name: "grant-ttl", Value: invite.TTL, Usage: "how long the grant opens, at most 168h (with --grant)"},
			&ucli.StringFlag{Name: "grant", Usage: "the grant key `ahto p2p join` printed on the node (psk networks): prints the pre-shared key sealed to that node"},
			&ucli.StringFlag{Name: "expires", Usage: "when the membership ends: a duration (720h), days (30d), a date (2027-01-31) or RFC 3339"},
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			if cmd.Bool("self") {
				return p2pAdmitSelf(ctx, cmd)
			}
			expires, err := parseExpires(cmd.String("expires"), time.Now())
			if err != nil {
				return err
			}
			return p2pSign(ctx, cmd, p2p.Entry{
				Action: p2p.ActAdmit, Name: cmd.String("name"), Roles: cmd.StringSlice("role"), Expires: expires, Invite: cmd.String("invite"),
			}, grantHook(cmd))
		},
	}
}

// p2pAdmitSelf is `ahto p2p admit --self`. A node the log already names is left as it is: a
// removed one comes back only by its peer id, never by this shortcut.
func p2pAdmitSelf(ctx context.Context, cmd *ucli.Command) error {
	if cmd.Args().Len() != 0 {
		return errors.New("p2p admit: --self takes no peer id")
	}
	for _, f := range []string{"role", "invite", "grant", "grant-ttl", "expires"} {
		if cmd.IsSet(f) {
			return fmt.Errorf("p2p admit: --self does not take --%s; admit this node by its peer id (ahto p2p id) to set it", f)
		}
	}
	s, n, err := p2pNetwork(ctx, cmd)
	if err != nil {
		return err
	}
	res, added, err := admitSelf(s, n, caKeyPath(cmd, s, n), cmd.String("name"))
	if err != nil {
		return err
	}
	m := res.Member
	switch {
	case added:
		_, err = fmt.Fprintf(cmd.Root().Writer, "this node, %s, is now a member of %s\nlog: %s, %d entries\n\nSend it out with `ahto p2p publish`, or SIGHUP a node that uses this log file.\n", m.ID, n.ID, res.LogPath, res.Len)
	case m.Live(time.Now()):
		_, err = fmt.Fprintf(cmd.Root().Writer, "this node, %s, is already a member of %s; nothing changed\n", m.ID, n.ID)
	default:
		err = fmt.Errorf("p2p admit: this node was a member of %s and was removed or has expired; to let it back in: ahto p2p admit %s --network %s", n.ID, m.ID, n.ID)
	}
	return err
}

func p2pRevokeCommand(network ucli.Flag) *ucli.Command {
	return &ucli.Command{
		Name:        "revoke",
		Usage:       "sign a peer out of the membership log",
		Description: "The nodes close its connections as the entry reaches them.",
		ArgsUsage:   "<peer id>",
		Flags:       []ucli.Flag{network, caKeyFlag},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			return p2pSign(ctx, cmd, p2p.Entry{Action: p2p.ActRevoke}, notWithSignIn)
		},
	}
}

// notWithSignIn refuses a revoke by the command once sign-in ran here for the network. The identity log
// is the gateway's, so the command cannot tell whether that log admits the peer; RevokeMember can.
func notWithSignIn(_ crypto.PrivKey, s p2p.Settings, n p2p.Network, id peer.ID) (func(p2p.Entry, string) (string, error), error) {
	if !n.Authority.Member {
		return nil, nil
	}
	// Its files decide, not the mark: with the setting on, the group runs whatever a mark that could
	// not be written says.
	if ran, err := groupRan(s, n); err != nil || !ran {
		return nil, err
	}
	return nil, p2p.CodedReason(codes.FailedPrecondition, p2p.ReasonIdentityMember, fmt.Errorf("sign-in runs on this machine for network %[1]s, and only the running gateway can read its identity log; nothing was signed. As an admin call `POST /v1/p2p/networks/%[1]s/members/%[2]s:revoke`. When that answers %[3]s, call `POST /v1/identity/revoke` with the body {\"workload_id\": %[2]q}", n.ID, id.String(), p2p.ReasonIdentityMember))
}

func p2pNetworkCommand(network ucli.Flag) *ucli.Command {
	return &ucli.Command{
		Name:        "network",
		Usage:       "print the membership log on this machine",
		Description: "Its CA, fingerprint and members.",
		Flags:       []ucli.Flag{network},
		Action:      p2pShowNetwork,
	}
}

func p2pPublishCommand(network ucli.Flag) *ucli.Command {
	return &ucli.Command{
		Name:        "publish",
		Usage:       "hand the membership log to the bootstrap peers, or to --to",
		Description: "They pass it on.",
		Flags: []ucli.Flag{
			network,
			&ucli.StringSliceFlag{Name: "to", Usage: "a peer's multiaddress ending in /p2p/<peer id>; repeat for several (default: the network's bootstrap)"},
		},
		Action: p2pPublish,
	}
}

func p2pPSKCommand(network ucli.Flag) *ucli.Command {
	return &ucli.Command{
		Name:        "psk",
		Usage:       "make a pre-shared key file for the network",
		Description: "Once per network. Only nodes that hold it can connect, over TCP only.",
		Flags: []ucli.Flag{
			network,
			&ucli.StringFlag{Name: "out", Usage: "where to write it (default: the network's psk_file, else <id>.psk in p2p.dir)"},
		},
		Action: p2pPSK,
	}
}

// p2pCAInit makes the CA key and the genesis entry, and for an authority member the founding
// log its group starts from (foundNetwork). Run again it changes nothing and
// prints the same.
func p2pCAInit(ctx context.Context, cmd *ucli.Command) error {
	s, n, err := p2pNetwork(ctx, cmd)
	if err != nil {
		return err
	}
	defer lockNetwork(n.ID)()
	made, err := initCA(s, n, cmd.String("ca-key"), n.CA)
	if err != nil {
		return err
	}
	key, ca, l, keyPath, logPath := made.Key, made.CA, made.Log, made.KeyPath, made.LogPath
	founded, next := "", ""
	if n.Authority.Member {
		if err := foundNetwork(s, n, key, l, nil); err != nil {
			return err
		}
		founded = "genesis: " + s.GenesisPath(n) + " (the authority group starts from it)\n"
		next = recoveryNext
	}
	_, err = fmt.Fprintf(cmd.Root().Writer, `network: %s
ca: %s
fingerprint: %s
ca key: %s (keep it on this machine, or offline; it signs every member)
log: %s
%s
Put the ca line in every node's config to let in the members of this log:
  p2p:
    networks:
      - id: %s
        ca: %s

Then: ahto p2p admit --self, if this machine's own node is in the network,
ahto p2p admit <peer id> --name <label> for every other node, and ahto p2p publish.
%s`, n.ID, ca, l.Fingerprint(), keyPath, logPath, founded, n.ID, ca, next)
	if err != nil || !cmd.Bool("wait") || !n.Authority.Member {
		return err
	}
	return waitRecovery(ctx, cmd)
}

// madeCA is what initCA made or found: the CA key, its public form, the log started by its
// genesis, and the files it created (Undo removes only those).
type madeCA struct {
	Key              crypto.PrivKey
	CA               string
	Log              *p2p.Log
	KeyPath, LogPath string
	madeKey, madeLog bool
	authorityDir     string // the network's authority folder, when this call made it (foundNetworkMade)
}

// Undo removes the CA key and the log this call created, never one that was there before.
func (m madeCA) Undo() {
	if m.madeLog {
		_ = os.Remove(m.LogPath)
		_ = os.Remove(m.LogPath + ".lock")
	}
	if m.authorityDir != "" {
		_ = os.RemoveAll(m.authorityDir)
	}
	if m.madeKey {
		_ = os.Remove(m.KeyPath)
	}
}

// foundNetworkMade is foundNetwork for a CreateNetwork: it records in made the authority folder
// when this call made it, so Undo takes it away. A folder that was there already is not
// this call's, and a failure inside leaves only what it was there before.
func foundNetworkMade(s p2p.Settings, n p2p.Network, made *madeCA) error {
	dir := s.AuthorityDir(n)
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		made.authorityDir = dir
	}
	if err := foundNetwork(s, n, made.Key, made.Log, nil); err != nil {
		if made.authorityDir != "" {
			_ = os.RemoveAll(made.authorityDir)
			made.authorityDir = ""
		}
		return err
	}
	return nil
}

// initCA makes network n's CA key (at keyOr, else the network's own path) and the membership
// log's genesis entry signed by it; run again it changes nothing. wantCA is the config's ca
// for n, which the key must match. It is the one CA and genesis maker, behind `ahto p2p ca init`
// and CreateNetwork with takes_invites. A failure undoes what this call made.
func initCA(s p2p.Settings, n p2p.Network, keyOr, wantCA string) (m madeCA, err error) {
	m.KeyPath = caKeyOr(keyOr, s, n)
	m.LogPath = s.LogPath(n)
	defer func() {
		if err != nil {
			m.Undo()
		}
	}()
	// What this call made is known from the making (a stat first would let two calls both
	// think they made it, and one's undo delete the other's key).
	if m.Key, _, m.madeKey, err = p2p.LoadKeyMade(m.KeyPath, true); err != nil {
		return m, err
	}
	if m.CA, err = p2p.PublicCA(m.Key); err != nil {
		return m, err
	}
	if wantCA != "" && wantCA != m.CA {
		return m, fmt.Errorf("p2p: the config's ca for network %s is %s, but the key at %s is %s", n.ID, wantCA, m.KeyPath, m.CA)
	}
	// Read and, when the log is empty, started under the file's lock.
	err = p2p.WithLogLock(m.LogPath, func() error {
		var err error
		if m.Log, err = p2p.LoadLog(m.LogPath, n.ID, nil, n.Fingerprint); err != nil {
			return err
		}
		switch {
		case m.Log.Len() == 0:
			if _, err := m.Log.Add(m.Key, p2p.Entry{Action: p2p.ActGenesis, Key: m.CA}); err != nil {
				return err
			}
			m.madeLog = true // under the log's lock: the one call that wrote the genesis
			return m.Log.Save(m.LogPath)
		case m.Log.CA() != m.CA:
			return fmt.Errorf("p2p: the log at %s already starts with another CA, %s", m.LogPath, m.Log.CA())
		}
		return nil
	})
	return m, err
}

// recoveryNext is what a new authority network still needs before it can be recovered
// (RFC 0014, "Recovery"): the founding guardian is this node alone, 1 of 1.
const recoveryNext = `
Recovery is not ready: this node is the one guardian (1 of 1). Start the node, then:
  ahto p2p guardian set <key>... --k 3   four keys or more, each held apart; every new guardian
                                         and this node sign (ahto p2p guardian sign <id>)
  ahto p2p guardian rehearse             then 3 guardians sign it
ahto p2p guardian list shows the recovery line; ahto p2p ca init --wait waits for it.
`

// foundNetwork writes the founding log of n, an authority member, once (RFC 0014): the CA's
// genesis with this node as its one guardian, the node key delegated as admin, the v1 log's
// live members as workloads, the owner, a person whose credential is the node key and who
// holds the admin role, the personal session policy, and the first certificate for the
// authority voters. first is a person's own key, a second credential of the owner, nil when
// there is none. A founding already there is kept, when its keys are this node's and first
// (foundingKeys); with first it gets what it lacks (authority.Carry). One by another CA is
// refused.
func foundNetwork(s p2p.Settings, n p2p.Network, ca crypto.PrivKey, v1 *p2p.Log, first []byte) error {
	path := s.GenesisPath(n)
	caKey, err := p2p.Ed25519(ca)
	if err != nil {
		return err
	}
	f, err := p2p.LoadLogV2(path, n.ID, p2p.TagEd25519(caKey[ed25519.SeedSize:]))
	if err != nil {
		return err
	}
	nk, self, err := p2p.LoadKey(s.KeyPath(n), true)
	if err != nil {
		return err
	}
	node, err := p2p.Ed25519(nk)
	if err != nil {
		return err
	}
	cred, err := p2p.KeyV2(node)
	if err != nil {
		return err
	}
	creds := [][]byte{cred}
	if first != nil {
		creds = append(creds, first)
	}
	if f.Len() > 0 {
		if err := foundingKeys(s, n, f, first != nil, creds...); err != nil || first == nil {
			return err
		}
		if mark, err := began(s, n); err != nil {
			return err
		} else if mark == "" { // before the key is in it
			if err := markBegan(s, n, beganPending); err != nil {
				return err
			}
		}
		was := f.Len()
		if err := authority.Carry(f, node, v1.Members(), foundingPerson, first, time.Now()); err != nil || f.Len() == was {
			return err
		}
		return f.Save(path)
	}
	boot, err := authorityVoters(n, self)
	if err != nil {
		return err
	}
	voters, err := groupKeys(boot)
	if err != nil {
		return err
	}
	guardian, root, err := openGuardian(s, n, node)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	err = authority.Found(f, authority.Founding{
		CA: caKey, Guardians: node[ed25519.SeedSize:], K: 1,
		Admin: node, Workloads: v1.Members(),
		Person: foundingPerson, Credentials: creds, Roles: identity.RoleAdmin,
		Profile:  p2p.ProfilePersonal,
		Guardian: guardian, Voters: voters,
	})
	if err != nil {
		return err
	}
	if first != nil {
		err = markBegan(s, n, beganPending)
	} else if err = os.Remove(signInBegan(s, n)); errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return err
	}
	return f.Save(path)
}

// freshFounding brings the founding this node wrote for n up to date before sign-in runs with it for
// the first time, so the two logs agree. A member log that is not there, or is another CA's, says
// nothing about anybody.
func freshFounding(s p2p.Settings, n p2p.Network) error {
	if mark, err := began(s, n); err != nil || mark != "" { // a first key brings it up to date
		return err
	}
	if ran, err := signInWasOn(s, n); err != nil || ran {
		return err
	}
	path := s.GenesisPath(n)
	f, err := p2p.LoadLogV2(path, n.ID, nil)
	if err != nil || f.Len() == 0 {
		return err
	}
	nk, _, err := p2p.LoadKey(s.KeyPath(n), false)
	if err != nil {
		return err
	}
	node, err := p2p.Ed25519(nk)
	if err != nil {
		return err
	}
	cred, err := p2p.KeyV2(node)
	if err != nil {
		return err
	}
	if _, ours := f.Snapshot().Credential(cred); !ours { // only the genesis, kept from another node's founding
		return nil
	}
	return p2p.WithLogLock(s.LogPath(n), func() error {
		v1, err := openLog(s.LogPath(n), n)
		if err != nil {
			return err
		}
		ca, err := p2p.ParseCA(v1.CA())
		if err == nil {
			_, err = p2p.LoadLogV2(path, n.ID, p2p.TagEd25519(ca))
		}
		if err != nil {
			slog.Warn("identity: the member log is not there or not this founding's, so sign-in begins with the devices of the founding", "network", n.ID, "path", s.LogPath(n), "err", err)
			return nil
		}
		was := f.Len()
		if err := authority.Carry(f, node, v1.Members(), foundingPerson, cred, time.Now()); err != nil || f.Len() == was {
			return err
		}
		if e, err := p2p.ParseV2(f.Since(f.Len() - 1)[0]); err == nil && p2p.TimeAhead(e.Time) {
			slog.Error("identity: the founding is dated ahead of this machine's clock, so sign-in waits until the clock has passed it; check the clock", "network", n.ID, "founding", time.Unix(int64(e.Time), 0)) //nolint:gosec // a unix time
		}
		return f.Save(path)
	})
}

// p2pSign signs e for the peer in the first argument into the local log.
// signHook runs in p2pSign after the CA key and log are loaded and before the entry is signed;
// a failure stops the sign, and the text it returns is printed after the entry.
// It returns a second step, run once the entry is added with its hash, whose text is printed.
type signHook func(ca crypto.PrivKey, s p2p.Settings, n p2p.Network, id peer.ID) (func(added p2p.Entry, hash string) (string, error), error)

func p2pSign(ctx context.Context, cmd *ucli.Command, e p2p.Entry, hook signHook) error {
	if cmd.Args().Len() != 1 {
		return fmt.Errorf("p2p %s: give one peer id", cmd.Name)
	}
	id, err := peer.Decode(cmd.Args().First())
	if err != nil {
		return fmt.Errorf("p2p %s: peer id: %w", cmd.Name, err)
	}
	s, n, err := p2pNetwork(ctx, cmd)
	if err != nil {
		return err
	}
	res, err := signEntry(s, n, caKeyPath(cmd, s, n), id, e, hook)
	if err != nil {
		return err
	}
	added := res.Added
	var b strings.Builder
	fmt.Fprintf(&b, "entry %d: %s %s", added.Index, added.Action, added.Peer)
	if added.Name != "" {
		fmt.Fprintf(&b, " (%s)", added.Name)
	}
	if e.Action == p2p.ActAdmit {
		fmt.Fprintf(&b, ", roles %s, expires %s", strings.Join(res.Member.Roles, ","), expiresText(res.Member.Expires))
	}
	fmt.Fprintf(&b, "\nlog: %s, %d entries\n\nSend it out with `ahto p2p publish`, or SIGHUP a node that uses this log file.\n%s", res.LogPath, res.Len, res.Extra)
	_, err = fmt.Fprint(cmd.Root().Writer, b.String())
	return err
}

// signed is a finished signEntry.
type signed struct {
	Added   p2p.Entry
	Member  p2p.Member // the peer's state after the entry
	LogPath string
	Log     *p2p.Log // the log with the entry in it
	Len     uint64
	Extra   string // what the hook's second step returned
}

// signEntry is the one implementation of `admit` and `revoke`, behind the commands and the
// gateway's AdmitMember: it signs e for peer id with the CA key at keyPath into the
// network's local log and saves it. It prints nothing.
func signEntry(s p2p.Settings, n p2p.Network, keyPath string, id peer.ID, e p2p.Entry, hook signHook) (signed, error) {
	e.Peer = id.String()
	key, _, err := p2p.LoadKey(keyPath, false)
	if err != nil {
		return signed{}, err
	}
	logPath := s.LogPath(n)
	var res signed
	// The log is read, added to and written back under the file's lock, so a node's save
	// or another admin command cannot land between and be lost.
	err = p2p.WithLogLock(logPath, func() error {
		var err error
		res, err = signEntryHeld(s, n, key, id, e, hook, logPath)
		return err
	})
	return res, err
}

// signEntryHeld is the body of signEntry, run holding the lock of the log file at logPath.
func signEntryHeld(s p2p.Settings, n p2p.Network, key crypto.PrivKey, id peer.ID, e p2p.Entry, hook signHook, logPath string) (signed, error) {
	l, err := openLog(logPath, n)
	if err != nil {
		return signed{}, err
	}
	if l.Len() == 0 {
		return signed{}, fmt.Errorf("p2p: no membership log at %s; run `ahto p2p ca init` first", logPath)
	}
	if e.Action == p2p.ActRevoke {
		if m, ok := l.Member(id); ok {
			e.Name = m.Name
		}
	}
	var after func(p2p.Entry, string) (string, error)
	if hook != nil {
		if after, err = hook(key, s, n, id); err != nil {
			return signed{}, err
		}
	}
	added, err := l.Add(key, e)
	if err != nil {
		return signed{}, err
	}
	var extra string
	if after != nil {
		_, head := l.Head()
		if extra, err = after(added, head); err != nil {
			return signed{}, err
		}
	}
	if err := l.Save(logPath); err != nil {
		return signed{}, p2p.Coded(codes.Internal, err)
	}
	m, _ := l.Member(id)
	return signed{Added: added, Member: m, LogPath: logPath, Log: l, Len: l.Len(), Extra: extra}, nil
}

// admitSelf signs this machine's node into network n's log as a member, with the CA key at
// keyPath. A node the log names already, live or not, keeps its entry, and added is false: a
// creation or a repeated command must not bring a removed node back.
func admitSelf(s p2p.Settings, n p2p.Network, keyPath, name string) (res signed, added bool, err error) {
	key, _, err := p2p.LoadKey(keyPath, false)
	if err != nil {
		return signed{}, false, err
	}
	_, self, err := p2p.LoadKey(s.KeyPath(n), false)
	if err != nil {
		return signed{}, false, err
	}
	logPath := s.LogPath(n)
	err = p2p.WithLogLock(logPath, func() error {
		l, err := openLog(logPath, n)
		if err != nil {
			return err
		}
		if m, ok := l.Member(self); ok {
			res = signed{Member: m, LogPath: logPath, Log: l, Len: l.Len()}
			return nil
		}
		res, err = signEntryHeld(s, n, key, self, p2p.Entry{Action: p2p.ActAdmit, Peer: self.String(), Name: name}, nil, logPath)
		added = err == nil
		return err
	})
	return res, added, err
}

// signInFingerprint is the fingerprint a sign-in challenge of network n names (the identity
// log's genesis, the one `ahto setup --gateway-network` pins), "" when this node holds none:
// the founder wrote the genesis file, a member keeps it when its identity log first commits
// (keepGenesis), so a member whose group has not synced yet holds none. A file that is damaged or
// of another CA than the settings name is an error.
func signInFingerprint(s p2p.Settings, n p2p.Network) (string, error) {
	ca, err := identityCA(n)
	if err != nil {
		return "", err
	}
	l, err := p2p.LoadLogV2(s.GenesisPath(n), n.ID, ca)
	if err != nil {
		return "", err
	}
	return l.Fingerprint(), nil
}

// p2pShowNetwork prints the local log.
func p2pShowNetwork(ctx context.Context, cmd *ucli.Command) error {
	s, n, err := p2pNetwork(ctx, cmd)
	if err != nil {
		return err
	}
	logPath := s.LogPath(n)
	l, err := openLog(logPath, n)
	if err != nil {
		return err
	}
	w := cmd.Root().Writer
	if l.Len() == 0 {
		_, err = fmt.Fprintf(w, "network: %s\nno membership log at %s\n", n.ID, logPath)
		return err
	}
	_, head := l.Head()
	_, _ = fmt.Fprintf(w, "network: %s\nca: %s\nfingerprint: %s\nentries: %d, head %s\nlog: %s\n", n.ID, l.CA(), l.Fingerprint(), l.Len(), head, logPath)
	switch fp, err := signInFingerprint(s, n); {
	case err != nil:
		_, _ = fmt.Fprintf(w, "sign-in fingerprint: not readable: %v\n", err)
	case fp != "":
		_, _ = fmt.Fprintf(w, "sign-in fingerprint: %s\n", fp)
	case n.Authority.Member:
		// A member keeps the identity log only through its authority group, not as a file.
		_, _ = fmt.Fprintf(w, "sign-in fingerprint: not kept on this node yet (a member keeps it once its authority group has synced the identity log); ahto setup prints the one the gateway signs in to\n")
	}
	_, _ = fmt.Fprintln(w)
	return writeTable(w, membersTable(l.Members(), time.Now()))
}

// membersTable is the members of a log as the text table of `ahto p2p network`. A name is
// shown without control characters, so a tab or a newline cannot add a column or a row.
func membersTable(ms []p2p.Member, now time.Time) table {
	t := newTable(len(ms), "NAME", "PEER", "ROLES", "EXPIRES", "STATE")
	for _, m := range ms {
		state := "live"
		switch {
		case m.Revoked:
			state = "revoked"
		case !m.Live(now):
			state = "expired"
		}
		t.Add(ui.Clean(m.Name), m.ID.String(), strings.Join(m.Roles, ","), expiresText(m.Expires), state)
	}
	return t
}

// p2pPublish is `ahto p2p publish`: publishLog, then its text.
func p2pPublish(ctx context.Context, cmd *ucli.Command) error {
	s, n, err := p2pNetwork(ctx, cmd)
	if err != nil {
		return err
	}
	res, err := publishLog(ctx, s, n, cmd.StringSlice("to"))
	w := cmd.Root().Writer
	for _, t := range res.Targets {
		if t.Err != nil {
			_, _ = fmt.Fprintf(w, "%s: %v\n", t.ID, t.Err)
			continue
		}
		_, _ = fmt.Fprintf(w, "%s: ok\n", t.ID)
	}
	if res.Head != "" {
		_, _ = fmt.Fprintf(w, "log: %d entries, head %s, fingerprint %s\n", res.Len, res.Head, res.Fingerprint)
	}
	return err
}

// publishTarget is one peer publishLog handed the log to.
type publishTarget struct {
	ID  peer.ID
	Err error
}

// published is a finished publishLog.
type published struct {
	Targets           []publishTarget
	Len               uint64
	Head, Fingerprint string
}

// errReloadLog is the way to apply a log change on the node that runs the gateway reading
// the log file: it cannot publish to itself.
const errReloadLog = "send SIGHUP to the running gateway to apply the change (`kill -HUP <pid>`, `docker kill -s HUP <container>`); until then a revoked peer stays connected"

// publishLog is the one implementation of `publish` and the gateway's PublishLog: it starts
// a client node with this machine's node key for the network and trades the log with each
// target (default: the network's bootstrap). A target lets the publisher in when the
// publisher is a live member of its log (on a members network the peer list lets nobody
// in). It prints nothing; it errors when no peer took the log.
func publishLog(ctx context.Context, s p2p.Settings, n p2p.Network, to []string) (published, error) {
	l, err := openLog(s.LogPath(n), n)
	if err != nil {
		return published{}, err
	}
	if l.Len() == 0 {
		return published{}, fmt.Errorf("p2p: no membership log at %s; run `ahto p2p ca init` first", s.LogPath(n))
	}
	n.CA, n.Admission = l.CA(), p2p.AdmitMembers
	if len(to) == 0 {
		to = n.Bootstrap
	}
	if len(to) == 0 {
		return published{}, errors.New("p2p publish: no peer to send the log to (none is connected and the network has no bootstrap peers); publish again once a member is connected, or give --to <multiaddress>. If this node is the bootstrap and runs the gateway that reads this log, " + errReloadLog)
	}
	// This node's own ID, when its key exists: a target that is this node cannot be dialled.
	_, self, _ := p2p.LoadKey(s.KeyPath(n), false)
	targets, kept := make([]peer.AddrInfo, 0, len(to)), make([]string, 0, len(to))
	for _, a := range to {
		ai, err := peer.AddrInfoFromString(a)
		if err != nil {
			return published{}, fmt.Errorf("p2p publish: %q: %w", a, err)
		}
		if self != "" && ai.ID == self {
			continue
		}
		targets, kept = append(targets, *ai), append(kept, a)
	}
	if len(targets) == 0 {
		return published{}, p2p.Coded(codes.FailedPrecondition, errors.New("p2p publish: the only target is this node itself, which holds this log: "+errReloadLog))
	}
	// The targets are bootstrap peers of this short-lived node, so its gater lets them in.
	n.Bootstrap = kept
	s.Mode, s.Listen, s.Announce = p2p.ModeClient, nil, nil
	s.NAT = p2p.NAT{PortMap: new(false), AutoNAT: new(false), HolePunching: new(false)}
	nd, err := p2p.New(s, n)
	if err != nil {
		return published{}, err
	}
	defer func() { _ = nd.Close() }()
	errs := nd.Publish(ctx, targets)
	length, head := l.Head()
	res := published{Len: length, Head: head, Fingerprint: l.Fingerprint()}
	ok := 0
	for i, err := range errs {
		res.Targets = append(res.Targets, publishTarget{ID: targets[i].ID, Err: err})
		if err == nil {
			ok++
		}
	}
	if ok == 0 {
		return res, p2p.Coded(codes.Unavailable, fmt.Errorf("p2p publish: no peer took the log: %w", errors.Join(errs...)))
	}
	return res, nil
}

// p2pPSK writes a new libp2p pre-shared key file and never overwrites one.
func p2pPSK(ctx context.Context, cmd *ucli.Command) error {
	s, n, err := p2pNetwork(ctx, cmd)
	if err != nil {
		return err
	}
	path := cmd.String("out")
	if path == "" {
		path = s.PSKPath(n)
	}
	if path == "" {
		path = filepath.Join(s.Dir, n.ID+".psk")
	}
	b := make([]byte, 32)
	_, _ = rand.Read(b) // crypto/rand.Read never fails
	if err := writePSKFile(path, b); err != nil {
		return err
	}
	_, err = fmt.Fprintf(cmd.Root().Writer, `psk: %s
Copy it to every node of network %s over a safe channel, and set in each config:
  p2p:
    networks:
      - id: %s
        psk_file: %s
A psk works over TCP only: listen and bootstrap addresses must be tcp.
`, path, n.ID, n.ID, path)
	return err
}

func caKeyPath(cmd *ucli.Command, s p2p.Settings, n p2p.Network) string {
	return caKeyOr(cmd.String("ca-key"), s, n)
}

// caKeyOr is the CA key file: the one given (--ca-key), else the network's own.
func caKeyOr(given string, s p2p.Settings, n p2p.Network) string {
	if given != "" {
		return given
	}
	return s.CAKeyPath(n)
}

// openLog reads the local log, checked against the config's ca when it has one.
func openLog(path string, n p2p.Network) (*p2p.Log, error) {
	var ca []byte
	if n.CA != "" {
		var err error
		if ca, err = p2p.ParseCA(n.CA); err != nil {
			return nil, err
		}
	}
	return p2p.LoadLog(path, n.ID, ca, n.Fingerprint)
}

// parseExpires reads --expires relative to now: a Go duration, a number of days
// ("30d"), a date or an RFC 3339 time. Empty is never.
func parseExpires(v string, now time.Time) (time.Time, error) {
	if v == "" {
		return time.Time{}, nil
	}
	if d, ok := strings.CutSuffix(v, "d"); ok {
		if days, err := strconv.Atoi(d); err == nil && days > 0 {
			return now.UTC().Add(time.Duration(days) * 24 * time.Hour).Truncate(time.Second), nil
		}
	}
	if d, err := time.ParseDuration(v); err == nil && d > 0 {
		return now.UTC().Add(d).Truncate(time.Second), nil
	}
	if t, err := time.Parse(time.DateOnly, v); err == nil {
		return t, nil
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t.UTC(), nil
	}
	return time.Time{}, fmt.Errorf("--expires %q: give a duration (720h), days (30d), a date (2027-01-31) or RFC 3339", v)
}

func expiresText(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return t.UTC().Format(time.RFC3339)
}

// writePSKFile writes a libp2p pre-shared key file, 0600 in a 0700 directory, and never
// replaces one: every node must hold the same key.
func writePSKFile(path string, key []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("p2p: %s already exists; every node must hold the same key, so it is not replaced", path)
	}
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(f, "/key/swarm/psk/1.0.0/\n/base16/\n%s\n", hex.EncodeToString(key)); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	return f.Close()
}

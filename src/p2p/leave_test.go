package p2p

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/protocol"
)

// leaveEnv is a server over temp files: network "acme" with a key, a log, a psk file and a
// revoked file under Dir. Forget and the reload hook record what they did, in order.
type leaveEnv struct {
	t      *testing.T
	s      Settings
	n      Network
	srv    *Server
	events []string
	reload error // what the reload hook answers
	pid    string
}

func newLeaveEnv(t *testing.T) *leaveEnv {
	t.Helper()
	e := &leaveEnv{t: t, s: testSettings(t, ModeServer), n: Network{ID: "acme", PSKFile: "acme.psk"}}
	_, id, err := LoadKey(e.s.KeyPath(e.n), true)
	if err != nil {
		t.Fatal(err)
	}
	e.pid = id.String()
	key, _, l := testMeshCA(t)
	_ = key
	for _, f := range []string{e.s.PSKPath(e.n), e.s.RevokedPath(e.n)} {
		if err := os.WriteFile(f, []byte("test"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Save(e.s.LogPath(e.n)); err != nil {
		t.Fatal(err)
	}
	e.s.Networks = []Network{e.n}
	e.srv = NewServer(nil, nil).WithOps(Ops{
		Saved: func(context.Context) (Settings, error) { return e.s, nil },
		Forget: func(_ context.Context, id string) error {
			e.events = append(e.events, "forget")
			e.s.Networks = slices.DeleteFunc(slices.Clone(e.s.Networks), func(n Network) bool { return n.ID == id })
			return nil
		},
		RevokedPath: func(id string) string { return e.s.RevokedPath(Network{ID: id}) },
	}).WithReload(func(context.Context) error {
		e.events = append(e.events, "reload")
		return e.reload
	})
	return e
}

func (e *leaveEnv) leave(confirm string, force bool, fp string) (*p2pv1.LeaveNetworkResponse, error) {
	return e.srv.LeaveNetwork(context.Background(), &p2pv1.LeaveNetworkRequest{Network: "acme", ConfirmPeerId: confirm, Force: force, ConfirmCaFingerprint: fp})
}

func (e *leaveEnv) exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func (e *leaveEnv) refusedUntouched(err error, code codes.Code, reason string) {
	e.t.Helper()
	if status.Code(err) != code || protocol.Reason(err) != reason {
		e.t.Fatalf("got %v (%s), want %v %s", err, protocol.Reason(err), code, reason)
	}
	if len(e.events) != 0 {
		e.t.Fatalf("a refusal changed something: %v", e.events)
	}
	for _, f := range []string{e.s.KeyPath(e.n), e.s.LogPath(e.n), e.s.PSKPath(e.n), e.s.RevokedPath(e.n)} {
		if !e.exists(f) {
			e.t.Fatalf("%s was deleted by a refused call", filepath.Base(f))
		}
	}
}

// The settings are written without the network, then the node is stopped, then the files go.
func TestLeaveNetworkOrderAndFiles(t *testing.T) {
	e := newLeaveEnv(t)
	res, err := e.leave(e.pid, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(e.events, []string{"forget", "reload"}) || res.FilesRemoved != 4 || res.RestartRequired {
		t.Fatalf("events %v, response %v", e.events, res)
	}
	for _, f := range []string{e.s.KeyPath(e.n), e.s.LogPath(e.n), e.s.PSKPath(e.n), e.s.RevokedPath(e.n)} {
		if e.exists(f) {
			t.Errorf("%s is still there", filepath.Base(f))
		}
	}
}

// A link at the key path is refused, and the file it points at is not read or deleted.
func TestLeaveNetworkRefusesSymlink(t *testing.T) {
	e := newLeaveEnv(t)
	target := filepath.Join(t.TempDir(), "other.key")
	if _, _, err := LoadKey(target, true); err != nil {
		t.Fatal(err)
	}
	key := e.s.KeyPath(e.n)
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, key); err != nil {
		t.Fatal(err)
	}
	_, err := e.leave(e.pid, false, "")
	if status.Code(err) != codes.FailedPrecondition || protocol.Reason(err) != ReasonPathRefused || len(e.events) != 0 {
		t.Fatalf("got %v, events %v", err, e.events)
	}
	if !e.exists(target) || !e.exists(e.s.LogPath(e.n)) || !e.exists(e.s.PSKPath(e.n)) {
		t.Fatal("a refused call deleted a file")
	}
}

// A directory at a file path, and a link to a directory on the way, are refused.
func TestLeaveNetworkRefusesDirectoryAndLinkedParent(t *testing.T) {
	e := newLeaveEnv(t)
	if err := os.Remove(e.s.PSKPath(e.n)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(e.s.PSKPath(e.n), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := e.leave(e.pid, false, "")
	if protocol.Reason(err) != ReasonPathRefused || len(e.events) != 0 {
		t.Fatalf("a directory: %v %v", err, e.events)
	}
	// psk_file in a sub folder that is a link out of Dir.
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "p.psk"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(e.s.PSKPath(e.n)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(e.s.Dir, "sub")); err != nil {
		t.Fatal(err)
	}
	e.s.Networks[0].PSKFile = "sub/p.psk"
	_, err = e.leave(e.pid, false, "")
	if protocol.Reason(err) != ReasonPathRefused || len(e.events) != 0 || !e.exists(filepath.Join(outside, "p.psk")) {
		t.Fatalf("a linked parent: %v %v", err, e.events)
	}
}

// A path outside the data directory (an absolute key_file, a ..) is refused whole.
func TestLeaveNetworkRefusesPathOutsideDataDir(t *testing.T) {
	for _, name := range []string{"absolute", "dotdot"} {
		t.Run(name, func(t *testing.T) {
			e := newLeaveEnv(t)
			outside := filepath.Join(t.TempDir(), "elsewhere.key")
			if _, _, err := LoadKey(outside, true); err != nil {
				t.Fatal(err)
			}
			kf := outside
			if name == "dotdot" {
				kf = filepath.Join("..", filepath.Base(filepath.Dir(outside)), "elsewhere.key")
				kf = filepath.Join(e.s.Dir, kf)
			}
			e.s.Networks[0].KeyFile = kf
			_, err := e.leave(e.pid, false, "")
			if protocol.Reason(err) != ReasonPathRefused || len(e.events) != 0 || !e.exists(outside) || !e.exists(e.s.LogPath(e.n)) {
				t.Fatalf("got %v, events %v", err, e.events)
			}
		})
	}
}

func TestLeaveNetworkWrongConfirm(t *testing.T) {
	e := newLeaveEnv(t)
	other := randomID(t).String()
	_, err := e.leave(other, false, "")
	e.refusedUntouched(err, codes.InvalidArgument, ReasonConfirmMismatch)
	_, err = e.leave("", false, "")
	e.refusedUntouched(err, codes.InvalidArgument, ReasonConfirmMismatch)
}

// A crash after the settings write: the network is out of the settings, the files remain. A
// repeat call finds them by their default names and deletes them.
func TestLeaveNetworkRepeatRemovesLeftovers(t *testing.T) {
	e := newLeaveEnv(t)
	e.reload = errors.New("stopped here")
	if _, err := e.leave(e.pid, false, ""); protocol.Reason(err) != ReasonReloadFailed {
		t.Fatalf("the first call: %v", err)
	}
	if len(e.s.Networks) != 0 || !e.exists(e.s.KeyPath(e.n)) || !e.exists(e.s.LogPath(e.n)) {
		t.Fatalf("after the crash: networks %v", e.s.Networks)
	}
	e.reload = nil
	e.events = nil
	res, err := e.leave(e.pid, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(e.events, "forget") || res.FilesRemoved != 3 { // key, log and revoked; the psk name was in the settings
		t.Fatalf("the repeat: events %v, %v", e.events, res)
	}
	if e.exists(e.s.KeyPath(e.n)) || e.exists(e.s.LogPath(e.n)) {
		t.Fatal("leftovers remain")
	}
	if _, err := e.leave(e.pid, false, ""); status.Code(err) != codes.NotFound {
		t.Fatalf("a third call: %v", err)
	}
}

// The node that holds the CA key leaves only with force and the log's fingerprint.
func TestLeaveNetworkLastCAHolder(t *testing.T) {
	e := newLeaveEnv(t)
	if err := os.WriteFile(e.s.CAKeyPath(e.n), []byte("test"), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := LoadLog(e.s.LogPath(e.n), "acme", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	fp := l.Fingerprint()
	for _, c := range []struct {
		force bool
		fp    string
	}{{false, ""}, {false, fp}, {true, ""}, {true, "deadbeef"}} {
		_, err := e.leave(e.pid, c.force, c.fp)
		e.refusedUntouched(err, codes.FailedPrecondition, ReasonLastCAHolder)
	}
	if _, err := e.leave(e.pid, true, fp); err != nil {
		t.Fatal(err)
	}
	if e.exists(e.s.CAKeyPath(e.n)) || e.exists(e.s.KeyPath(e.n)) {
		t.Fatal("the keys remain after a forced leave")
	}
}

// A node that stays running (no reload hook) keeps its files.
func TestLeaveNetworkKeepsFilesOfARunningNode(t *testing.T) {
	e := newLeaveEnv(t)
	s := testSettings(t, ModeServer)
	keyFor(t, s)
	nd := start(t, s, Network{ID: "acme"})
	e.srv.Swap([]*Node{nd})
	_, err := e.leave(e.pid, false, "")
	if protocol.Reason(err) != ReasonReloadFailed || !e.exists(e.s.KeyPath(e.n)) {
		t.Fatalf("got %v", err)
	}
}

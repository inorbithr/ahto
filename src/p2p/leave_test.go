package p2p

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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

// The last-seen and addresses files go too, also when the node writes them for the first
// time as it closes.
func TestLeaveNetworkDeletesSavedState(t *testing.T) {
	for _, late := range []bool{false, true} {
		e := newLeaveEnv(t)
		files := []string{e.s.SeenPath(e.n), e.s.AddrsPath(e.n)}
		write := func() {
			for _, f := range files {
				if err := os.WriteFile(f, []byte("{}"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		if late {
			e.srv.WithReload(func(context.Context) error { write(); return nil })
		} else {
			write()
		}
		res, err := e.leave(e.pid, false, "")
		if err != nil || res.GetFilesRemoved() != 6 || slices.ContainsFunc(files, e.exists) {
			t.Errorf("late %v: %v %v, a file is there: %v", late, res, err, slices.ContainsFunc(files, e.exists))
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

// addBeta adds network "beta" with its own key and files to the settings, then lets mutate
// make it share a file with acme.
func (e *leaveEnv) addBeta(mutate func(b *Network)) {
	e.t.Helper()
	b := Network{ID: "beta", PSKFile: "beta.psk"}
	if _, _, err := LoadKey(e.s.KeyPath(b), true); err != nil {
		e.t.Fatal(err)
	}
	mutate(&b)
	e.s.Networks = append(e.s.Networks, b)
}

// No leave deletes a file another network keeps, and none fails for it: a key_file or
// psk_file two networks share, a key_file that names another network's log, and a
// default-named leftover key another network points at are kept, the rest is deleted.
func TestLeaveNetworkKeepsFilesAnotherNetworkKeeps(t *testing.T) {
	for _, tc := range []struct {
		name   string
		setup  func(e *leaveEnv)
		shared func(e *leaveEnv) string // the file the other network keeps
		kind   string
	}{
		{"shared key_file", func(e *leaveEnv) { e.addBeta(func(b *Network) { b.KeyFile = "acme.key" }) }, func(e *leaveEnv) string { return e.s.KeyPath(e.n) }, "key"},
		{"shared psk_file", func(e *leaveEnv) { e.addBeta(func(b *Network) { b.PSKFile = "acme.psk" }) }, func(e *leaveEnv) string { return e.s.PSKPath(e.n) }, "psk"},
		{"key_file names another network's log", func(e *leaveEnv) { e.addBeta(func(b *Network) { b.KeyFile = "acme.members" }) }, func(e *leaveEnv) string { return e.s.LogPath(e.n) }, "log"},
		{"leftover default-named key another network points at", func(e *leaveEnv) {
			e.addBeta(func(b *Network) { b.KeyFile = "acme.key" })
			e.s.Networks = slices.DeleteFunc(e.s.Networks, func(n Network) bool { return n.ID == "acme" }) // acme is a leftover
		}, func(e *leaveEnv) string { return e.s.KeyPath(e.n) }, "key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newLeaveEnv(t)
			tc.setup(e)
			shared := tc.shared(e)
			own := []string{e.s.KeyPath(e.n), e.s.LogPath(e.n), e.s.PSKPath(e.n), e.s.RevokedPath(e.n)}
			res, err := e.leave(e.pid, false, "")
			if err != nil {
				t.Fatalf("leave: %v", err)
			}
			if !e.exists(shared) {
				t.Fatalf("the shared %s file was deleted", tc.kind)
			}
			if res.FilesRemoved == 0 {
				t.Fatal("nothing else was deleted")
			}
			for _, f := range own {
				if f == e.s.PSKPath(e.n) && strings.HasPrefix(tc.name, "leftover") {
					continue // a leftover names no psk: its psk is not found by default name
				}
				if f != shared && e.exists(f) {
					t.Errorf("%s was not deleted", filepath.Base(f))
				}
			}
			if tc.kind == "key" { // the other network still loads the key it names
				if _, _, err := LoadKey(shared, false); err != nil {
					t.Fatalf("the other network's key: %v", err)
				}
			}
			if _, err := e.s.Network("beta"); err != nil {
				t.Fatalf("beta left the settings: %v", err)
			}
		})
	}
}

// Settings that make two networks name one file still validate; SharedFiles names each.
func TestValidateAllowsSharedNetworkFiles(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		b          Network
	}{
		{"key_file", "networks[1].key_file", Network{ID: "beta", KeyFile: "acme.key"}},
		{"psk_file", "networks[1].psk_file", Network{ID: "beta", PSKFile: "acme.psk"}},
		{"key_file is another's log", "networks[1].key_file", Network{ID: "beta", KeyFile: "acme.members"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testSettings(t, ModeServer)
			a := Network{ID: "acme", PSKFile: "acme.psk", Listen: []string{"/ip4/127.0.0.1/tcp/0"}}
			tc.b.Listen = []string{"/ip4/127.0.0.1/tcp/0"}
			s.Networks = []Network{a, tc.b}
			if err := s.Validate(); err != nil {
				t.Fatalf("Validate = %v, want none", err)
			}
			if w := s.SharedFiles(); len(w) != 1 || !strings.Contains(w[0], tc.want) {
				t.Fatalf("SharedFiles = %v, want one naming %s", w, tc.want)
			}
			s.Networks[1] = Network{ID: "beta", Listen: tc.b.Listen}
			if w := s.SharedFiles(); len(w) != 0 {
				t.Fatalf("separate files: %v", w)
			}
		})
	}
}

// A revoke waits for a leave (or any reload) in progress: it cannot write the revoked file
// again after the leave deleted it.
func TestRevokeInviteWaitsForTheReloadMutex(t *testing.T) {
	dir := t.TempDir()
	srv := NewServer([]*Node{{n: Network{ID: "acme"}, pair: newPairing("acme")}}, nil).WithOps(Ops{RevokedPath: func(id string) string { return filepath.Join(dir, id+".revoked") }})
	srv.rl.mu.Lock()
	done := make(chan error, 1)
	go func() {
		_, err := srv.RevokeInvite(t.Context(), &p2pv1.RevokeInviteRequest{Network: "acme", InviteId: NewInviteID()})
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("RevokeInvite ran under a held reload mutex: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	srv.rl.mu.Unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

//go:build linux

package firecracker

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/sandbox/wire"
)

// isolate points the host-wide paths the provider claims at a temp dir.
func isolate(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	root, lock, files := cgroupRoot, idLockFile, idFiles
	t.Cleanup(func() { cgroupRoot, idLockFile, idFiles = root, lock, files })
	cgroupRoot = filepath.Join(d, "cgroup")
	idLockFile = filepath.Join(d, "ids")
	idFiles.passwd, idFiles.group = filepath.Join(d, "passwd"), filepath.Join(d, "group")
	idFiles.subuid, idFiles.subgid = filepath.Join(d, "subuid"), filepath.Join(d, "subgid")
	return d
}

func write(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Two providers with their own base directories still collide when they share the
// parent cgroup (each Sweep kills the other's sandboxes) or overlap in uids (a jail of one
// runs as a jail of the other). Before the fix only the base directory was locked, and
// both second claims below passed.
func TestClaimRefusesASharedCgroupOrUIDRange(t *testing.T) {
	d := isolate(t)
	cfg := Config{ParentCgroup: "ahto-sandbox", UIDBase: 900000, MaxSandboxes: 64}
	first := &host{base: filepath.Join(d, "a")}
	for _, b := range []string{"a", "b", "c", "e"} {
		if err := os.Mkdir(filepath.Join(d, b), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := first.claim(cfg); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.unlock() }()
	same := &host{base: filepath.Join(d, "b")}
	if err := same.claim(cfg); err == nil || !strings.Contains(err.Error(), "cgroup") {
		t.Errorf("a shared parent cgroup: %v", err)
	}
	_ = same.unlock()
	overlap := &host{base: filepath.Join(d, "c")}
	if err := overlap.claim(Config{ParentCgroup: "other", UIDBase: 900063, MaxSandboxes: 8}); err == nil || !strings.Contains(err.Error(), "overlap") {
		t.Errorf("an overlapping uid range: %v", err)
	}
	_ = overlap.unlock()
	apart := &host{base: filepath.Join(d, "e")}
	if err := apart.claim(Config{ParentCgroup: "other", UIDBase: 900064, MaxSandboxes: 8}); err != nil {
		t.Errorf("a separate cgroup and range: %v", err)
	}
	_ = apart.unlock()
	// Once the first provider lets go, its cgroup and range are free again.
	if err := first.unlock(); err != nil {
		t.Fatal(err)
	}
	again := &host{base: filepath.Join(d, "b")}
	if err := again.claim(cfg); err != nil {
		t.Errorf("after the first provider closed: %v", err)
	}
	_ = again.unlock()
}

// The uid range must not reach a user, a group or a subordinate id range of the host.
func TestIDsFree(t *testing.T) {
	d := isolate(t)
	if err := idsFree(900000, 64); err != nil {
		t.Fatalf("no id files: %v", err)
	}
	write(t, filepath.Join(d, "passwd"), "root:x:0:0:root:/root:/bin/sh\nalice:x:900005:900005::/home/alice:/bin/sh\n")
	write(t, filepath.Join(d, "group"), "# comment\nbuilders:x:950010:\n")
	write(t, filepath.Join(d, "subuid"), "bob:100000:65536\n")
	write(t, filepath.Join(d, "subgid"), "bad line\ncarol:200000:10\n")
	for _, c := range []struct {
		base int
		who  string
	}{{900000, "alice"}, {950000, "builders"}, {165500, "bob"}, {199995, "carol"}} {
		if err := idsFree(c.base, 64); err == nil || !strings.Contains(err.Error(), c.who) {
			t.Errorf("uids from %d: %v, want a refusal naming %s", c.base, err, c.who)
		}
	}
	for _, base := range []int{900006, 165536, 300000} {
		if err := idsFree(base, 64); err != nil {
			t.Errorf("uids from %d: %v", base, err)
		}
	}
}

// Sweep must not remove a sandbox that a Create reserved after Sweep started. The hook
// reserves one between Sweep's start and its listing of the jails; before the fix
// Sweep judged it by a list of live sandboxes taken earlier and removed its jail.
func TestSweepSparesASandboxCreatedMeanwhile(t *testing.T) {
	d := isolate(t)
	h := &host{jails: filepath.Join(d, "jails"), cgroups: filepath.Join(d, "nocgroup"), slots: make([]*vm, 4), sweeping: map[string]bool{}}
	p := &Provider{cfg: Config{UIDBase: 900000, MaxSandboxes: 4, ParentMemoryMiB: 2048, ParentPIDs: 256}, h: h}
	for _, id := range []string{"old"} {
		if err := os.MkdirAll(filepath.Join(h.jails, id, "root"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	defer func() { sweepHook = nil }()
	sweepHook = func() {
		sweepHook = nil
		if err := h.reserve(&vm{p: p}, size{id: "new"}); err != nil {
			t.Error(err)
		}
		if err := os.MkdirAll(filepath.Join(h.jails, "new", "root"), 0o700); err != nil {
			t.Error(err)
		}
	}
	if err := p.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(h.jails, "new")); err != nil {
		t.Errorf("the new sandbox's jail was swept: %v", err)
	}
	if _, err := os.Stat(filepath.Join(h.jails, "old")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the old jail stayed: %v", err)
	}
	// While an id is being swept, Create refuses it.
	h.sweeping["busy"] = true
	if err := h.reserve(&vm{p: p}, size{id: "busy"}); err == nil {
		t.Error("an id being swept was reserved")
	}
}

// A guest that never powers off cannot hold Stop forever: past stopWait it is killed and
// Stop says so. Before the fix Stop waited as long as ctx, here without end.
func TestStopIsBounded(t *testing.T) {
	d := t.TempDir()
	cg := filepath.Join(d, "cg")
	if err := os.Mkdir(cg, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(cg, "cgroup.events"), "populated 1\n")
	write(t, filepath.Join(cg, "cgroup.kill"), "")
	sw, kw := stopWait, killWait
	t.Cleanup(func() { stopWait, killWait = sw, kw })
	stopWait, killWait = 100*time.Millisecond, 100*time.Millisecond
	v := &vm{j: jail{id: "stuck", cgroup: cg}}
	v.agent = wire.Client{Dial: func(context.Context) (net.Conn, error) { return nil, errors.New("no agent") }}
	done := make(chan error, 1)
	go func() { done <- v.Stop(context.Background()) }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "did not power off within") {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Stop waited past its bound")
	}
}

// claimed returns a provider that holds the base, the parent cgroup and the uid range in
// d, as New leaves one, without the root New needs.
func claimed(t *testing.T, d string) *Provider {
	t.Helper()
	h := &host{base: filepath.Join(d, "base"), madeBase: true, slots: make([]*vm, 2), sweeping: map[string]bool{}}
	h.jails = filepath.Join(h.base, "firecracker")
	if err := os.MkdirAll(h.jails, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{ParentCgroup: "ahto-sandbox", UIDBase: 900000, MaxSandboxes: 2, ParentMemoryMiB: 2048, ParentPIDs: 256}
	if err := h.claim(cfg); err != nil {
		t.Fatal(err)
	}
	return &Provider{cfg: cfg, h: h}
}

// Close removes what the provider made once it is empty: the parent cgroup, the jails
// directory and the base directory New made. Before the fix all three stayed, and the
// parent cgroup came back after every run.
func TestCloseRemovesWhatItMade(t *testing.T) {
	d := isolate(t)
	p := claimed(t, d)
	cg := filepath.Join(cgroupRoot, "ahto-sandbox")
	if _, err := os.Stat(cg); err != nil {
		t.Fatalf("claim made no parent cgroup: %v", err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{cg, p.h.jails, p.h.base} {
		if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s stayed after Close: %v", dir, err)
		}
	}
	// The next provider takes the same base and cgroup as if they were new.
	again := claimed(t, d)
	if err := again.Close(); err != nil {
		t.Fatal(err)
	}
}

// What is not empty stays and is named; nothing is forced. A base directory that New
// did not make stays even when empty.
func TestCloseLeavesWhatIsNotEmpty(t *testing.T) {
	d := isolate(t)
	p := claimed(t, d)
	stray := filepath.Join(p.h.jails, "stray")
	if err := os.Mkdir(stray, 0o700); err != nil {
		t.Fatal(err)
	}
	err := p.Close()
	if err == nil || !strings.Contains(err.Error(), p.h.jails) {
		t.Fatalf("Close = %v, want it to name %s", err, p.h.jails)
	}
	if _, err := os.Stat(stray); err != nil {
		t.Errorf("a stray jail was removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cgroupRoot, "ahto-sandbox")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the empty cgroup stayed: %v", err)
	}
	if err := os.Remove(stray); err != nil {
		t.Fatal(err)
	}
	kept := claimed(t, d)
	kept.h.madeBase = false
	if err := kept.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(kept.h.base); err != nil {
		t.Errorf("a base New did not make was removed: %v", err)
	}
}

// A provider that opened the parent cgroup before another one's Close removed it must
// not hold a lock on the removed directory: the next provider would make a new one at
// the same path and both would run there.
func TestLockOnARemovedCgroupIsRefused(t *testing.T) {
	d := isolate(t)
	dir := filepath.Join(d, "cg")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := stillAt(f, dir); err == nil {
		t.Error("a lock on a removed directory was taken as the one at its path")
	}
	g, err := lockCgroup(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = g.Close()
}

// What a host killed with SIGKILL leaves, jails with their disks and sockets, sandbox
// cgroups (with groups below them) and a jail without a group or a group without a jail,
// is all removed by the next start's Sweep; a folder that is not a sandbox's id stays.
func TestSweepRemovesWhatAKilledHostLeft(t *testing.T) {
	d := isolate(t)
	h := &host{jails: filepath.Join(d, "jails"), cgroups: filepath.Join(d, "cg"), slots: make([]*vm, 4), sweeping: map[string]bool{}}
	p := &Provider{cfg: Config{UIDBase: 900000, MaxSandboxes: 4, ParentMemoryMiB: 2048, ParentPIDs: 256}, h: h}
	mk := func(path string, files ...string) {
		t.Helper()
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			write(t, filepath.Join(path, f), "x")
		}
	}
	mk(filepath.Join(h.jails, "g1", "root", "run"), "work.ext4")                         // a guest's jail, with its disk
	write(t, filepath.Join(h.jails, "g1", "root", "run", "v.sock_1024"), "")             // and the vsock socket
	mk(filepath.Join(h.cgroups, "g1", "firecracker"), "cgroup.events")                   // its group, with one below it
	write(t, filepath.Join(h.cgroups, "g1", "cgroup.events"), "populated 0\nfrozen 0\n") // no process left
	write(t, filepath.Join(h.cgroups, "g1", "firecracker", "cgroup.events"), "populated 0\n")
	mk(filepath.Join(h.jails, "g2", "root")) // a jail with no group
	mk(filepath.Join(h.cgroups, "g3"))       // a group with no jail
	write(t, filepath.Join(h.cgroups, "g3", "cgroup.events"), "populated 0\n")
	mk(filepath.Join(h.jails, "not_an_id")) // not a sandbox's
	if err := p.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{
		filepath.Join(h.jails, "g1"), filepath.Join(h.jails, "g2"),
		filepath.Join(h.cgroups, "g1"), filepath.Join(h.cgroups, "g3"),
	} {
		if _, err := os.Lstat(gone); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s stayed: %v", gone, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(h.jails, "not_an_id")); err != nil {
		t.Errorf("a folder that is no sandbox's was swept: %v", err)
	}
}

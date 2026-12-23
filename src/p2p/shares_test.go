package p2p

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

func TestSharesAllows(t *testing.T) {
	nets := []Network{
		{ID: "acme", Share: []Share{{Repo: "example.com/acme/*", Access: "read"}, {Repo: "example.com/acme/app", Access: "run"}}},
		{ID: "demo"},
	}
	s := NewShares(nets)
	cases := []struct {
		network, repo string
		a             Access
		want          bool
	}{
		{"acme", "example.com/acme/lib", AccessRead, true},
		{"acme", "example.com/acme/lib", AccessRun, false},
		{"acme", "example.com/acme/app", AccessRun, true},
		{"acme", "example.com/acme/app", AccessRead, true}, // run implies read
		{"acme", "example.com/acme/app/sub", AccessRead, false},
		{"acme", "example.com/other/app", AccessRead, false},
		{"acme", "", AccessRead, false},
		{"acme", "example.com/acme/lib", AccessNone, false},
		{"demo", "example.com/acme/lib", AccessRead, false}, // no shares
		{"nope", "example.com/acme/lib", AccessRead, false}, // unknown network
	}
	for _, c := range cases {
		if got := s.Allows(c.network, c.repo, c.a); got != c.want {
			t.Errorf("Allows(%q, %q, %d) = %v, want %v", c.network, c.repo, c.a, got, c.want)
		}
	}

	nets[0].Share = nets[0].Share[1:] // reload without the glob
	s.Set(nets)
	if s.Allows("acme", "example.com/acme/lib", AccessRead) {
		t.Error("a removed share still allows")
	}
	if !s.Allows("acme", "example.com/acme/app", AccessRun) {
		t.Error("a kept share stopped allowing")
	}
	if got := s.List("acme"); len(got) != 1 || got[0] != (Share{Repo: "example.com/acme/app", Access: "run"}) {
		t.Errorf("List(acme) = %v, want the kept run share", got)
	}
	if got := s.List("demo"); got != nil {
		t.Errorf("List(demo) = %v, want nil", got)
	}
	s.Set([]Network{{ID: "acme", Share: []Share{{Repo: "example.com/x", Access: "write"}}}})
	if got := s.List("acme"); got != nil {
		t.Errorf("List kept an entry Set drops: %v", got)
	}
	if (&Shares{}).Allows("acme", "example.com/acme/app", AccessRead) {
		t.Error("empty Shares allows")
	}
	if NewShares([]Network{{ID: "x", Share: []Share{{Repo: "", Access: "run"}, {Repo: "*", Access: "write"}}}}).Allows("x", "a/b", AccessRead) {
		t.Error("an invalid entry shares")
	}
}

func BenchmarkSharesAllows(b *testing.B) {
	s := NewShares([]Network{{ID: "acme", Share: []Share{
		{Repo: "example.com/acme/*", Access: "read"},
		{Repo: "example.com/team/*", Access: "run"},
	}}})
	b.ReportAllocs()
	for b.Loop() {
		if !s.Allows("acme", "example.com/team/app", AccessRun) {
			b.Fatal("refused")
		}
	}
}

func TestSharesNilAllowsNothing(t *testing.T) {
	var s *Shares
	if s.Allows("acme", "example.com/acme/app", AccessRead) {
		t.Fatal("a nil Shares allowed a repository")
	}
}

// A never_share entry beats every share glob, however wide (RFC 0062), and a share or dispatch
// entry that names a barred repository outright refuses the config.
func TestSharesNeverBarsWideGlob(t *testing.T) {
	s := NewShares([]Network{{ID: "acme", Share: []Share{{Repo: "*/*/*", Access: "run"}}}})
	const private = "example.com/acme/private"
	if !s.Allows("acme", private, AccessRead) {
		t.Fatal("setup: the wide glob shares nothing")
	}
	if err := s.SetNever([]string{"example.com/acme/private", "example.com/closed/*"}); err != nil {
		t.Fatal(err)
	}
	for repo, want := range map[string]bool{
		private:                      false,
		"example.com/closed/app":     false,
		"example.com/closed/x":       false,
		"example.com/acme/public":    true,
		"example.com/acme/private-2": true,
	} {
		if got := s.Allows("acme", repo, AccessRun); got != want {
			t.Errorf("Allows(%q) = %v, want %v", repo, got, want)
		}
		if got := s.Barred(repo); got == want {
			t.Errorf("Barred(%q) = %v", repo, got)
		}
	}
	if !s.Barring() {
		t.Error("Barring is false with a list")
	}
	// A bad entry fails closed: the list in force stays, nothing is dropped (RFC 0062).
	if err := s.SetNever([]string{"example.com/acme/private", "bad[glob"}); err == nil {
		t.Error("a list with a bad glob was taken")
	}
	if !s.Barred(private) || !s.Barred("example.com/closed/app") {
		t.Error("a refused list changed the list in force")
	}
	_ = s.SetNever(nil)
	if s.Barring() || !s.Allows("acme", private, AccessRead) {
		t.Error("an emptied list still bars")
	}
	var none *Shares
	if none.Barred(private) || none.Barring() {
		t.Error("a nil Shares bars")
	}
}

// A lower-case never_share entry bars a key crawled in mixed case, at every way out: owner and
// repo names are not case-sensitive (issue 1870).
func TestSharesNeverIgnoresCase(t *testing.T) {
	s := NewShares([]Network{{ID: "acme", Share: []Share{{Repo: "*/*/*", Access: "run"}}}})
	if err := s.SetNever([]string{"github.com/acme/*", "github.com/one/private"}); err != nil {
		t.Fatal(err)
	}
	for repo, barred := range map[string]bool{
		"github.com/Acme/app":    true,
		"github.com/acme/App":    true,
		"GitHub.com/acme/app":    true,
		"github.com/One/Private": true,
		"github.com/Other/app":   false,
	} {
		if got := s.Barred(repo); got != barred {
			t.Errorf("Barred(%q) = %v, want %v", repo, got, barred)
		}
		if got := s.Allows("acme", repo, AccessRead); got == barred {
			t.Errorf("Allows(%q) = %v with Barred %v", repo, got, barred)
		}
	}
	if s.Barred("github.com/Acme/app/deep") { // * stays one segment
		t.Error("* crossed a slash")
	}
	if err := CheckNeverShare([]string{"github.com/acme/*"}, []Network{{ID: "acme", Share: []Share{{Repo: "github.com/Acme/app", Access: "read"}}}}, nil); err == nil {
		t.Error("a share naming a barred repository in other case started")
	}
}

// The allow side folds case only on a case-insensitive forge; the deny side folds on every host.
func TestSharesAllowSideCaseByHost(t *testing.T) {
	s := NewShares([]Network{{ID: "acme", Share: []Share{
		{Repo: "github.com/acme/*", Access: "read"},
		{Repo: "git.example.com/acme/*", Access: "read"},
		{Repo: "file:/srv/acme/app", Access: "read"},
	}}})
	for repo, want := range map[string]bool{
		"github.com/Acme/app":      true,
		"git.example.com/acme/app": true,
		"git.example.com/Acme/app": false, // another repository on a case-sensitive host
		"file:/srv/acme/app":       true,
		"file:/srv/Acme/app":       false,
	} {
		if got := s.Allows("acme", repo, AccessRead); got != want {
			t.Errorf("Allows(%q) = %v, want %v", repo, got, want)
		}
	}
	if err := s.SetNever([]string{"git.example.com/acme/*", "file:/srv/acme/*"}); err != nil {
		t.Fatal(err)
	}
	for _, repo := range []string{"git.example.com/Acme/app", "git.example.com/acme/app", "file:/srv/Acme/app"} {
		if !s.Barred(repo) {
			t.Errorf("Barred(%q) = false", repo)
		}
	}
}

func TestCheckNeverShare(t *testing.T) {
	never := []string{"example.com/acme/private", "example.com/closed/*"}
	nets := func(repo string) []Network {
		return []Network{{ID: "acme", Share: []Share{{Repo: repo, Access: "read"}}}}
	}
	for _, c := range []struct {
		name     string
		never    []string
		nets     []Network
		dispatch []string
		bad      bool
	}{
		{"nothing barred", nil, nets("example.com/acme/private"), []string{"example.com/acme/private"}, false},
		{"wide share is filtered at check time", never, nets("*/*/*"), []string{"example.com/*/*"}, false},
		{"explicit share", never, nets("example.com/acme/private"), nil, true},
		{"explicit share under a never glob", never, nets("example.com/closed/app"), nil, true},
		{"explicit dispatch repo", never, nil, []string{"example.com/closed/app"}, true},
		{"unrelated explicit entry", never, nets("example.com/acme/public"), []string{"example.com/acme/public"}, false},
		{"bad never glob", []string{"bad[glob"}, nil, nil, true},
	} {
		if err := CheckNeverShare(c.never, c.nets, c.dispatch); (err != nil) != c.bad {
			t.Errorf("%s: %v, want refusal %v", c.name, err, c.bad)
		}
	}
}

// BenchmarkSharesAllowsNever is BenchmarkSharesAllows with a never_share list that does not
// match: the cost of the rule on the path a shared repository takes.
func BenchmarkSharesAllowsNever(b *testing.B) {
	s := NewShares([]Network{{ID: "acme", Share: []Share{
		{Repo: "example.com/acme/*", Access: "read"},
		{Repo: "example.com/team/*", Access: "run"},
	}}})
	_ = s.SetNever([]string{"example.com/closed/*", "example.com/private/app"})
	b.ReportAllocs()
	for b.Loop() {
		if !s.Allows("acme", "example.com/team/app", AccessRun) {
			b.Fatal("refused")
		}
	}
}

// nodeFixture is a policy per log version with nodes admitted under each role set, plus the
// cases a role check must not be fooled by.
type nodeFixture struct {
	p                                           *Policy
	member, relay, relayBoot, client, outside   peer.ID
	revoked, expired, disabled, v2RelayV1Member peer.ID
}

func nodeFixtures(t testing.TB) map[string]nodeFixture {
	t.Helper()
	out := map[string]nodeFixture{}

	// v1
	key, _, l := testMeshCA(t)
	f := nodeFixture{member: randomID(t), relay: randomID(t), relayBoot: randomID(t), client: randomID(t),
		revoked: randomID(t), expired: randomID(t), disabled: randomID(t), outside: randomID(t)}
	for id, roles := range map[peer.ID][]string{
		f.member: {RoleMember}, f.relay: {RoleRelay}, f.relayBoot: {RoleRelay, RoleBootstrap},
		f.client: {RoleMember, RoleClient}, f.revoked: {RoleMember}, f.disabled: {RoleMember},
	} {
		if _, err := l.Add(key, Entry{Action: ActAdmit, Peer: id.String(), Name: "n", Roles: roles}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := l.Add(key, Entry{Action: ActRevoke, Peer: f.revoked.String()}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Add(key, Entry{Action: ActAdmit, Peer: f.expired.String(), Roles: []string{RoleMember}, Expires: time.Now().Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	off := false
	f.p = NewPolicy(randomID(t), Network{ID: "acme", Peers: []Peer{{ID: f.disabled.String(), Enabled: &off}}}, l)
	out["v1"] = f

	// v2, with v1 saying member for the node v2 names relay-only
	k1, _, l1 := testMeshCA(t)
	g := nodeFixture{member: randomID(t), relay: randomID(t), relayBoot: randomID(t), client: randomID(t),
		revoked: randomID(t), outside: randomID(t), v2RelayV1Member: randomID(t)}
	if _, err := l1.Add(k1, Entry{Action: ActAdmit, Peer: g.v2RelayV1Member.String(), Name: "n", Roles: []string{RoleMember}}); err != nil {
		t.Fatal(err)
	}
	v := newV2(t)
	v.add(t, v.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte("p1"), []byte("Ada")}})
	var revAdm []byte
	for id, bits := range map[peer.ID]uint64{
		g.member: uint64(roleBit(RoleMember)), g.relay: uint64(roleBit(RoleRelay)),
		g.relayBoot: uint64(roleBit(RoleRelay) | roleBit(RoleBootstrap)),
		g.client:    uint64(roleBit(RoleMember) | roleBit(RoleClient)), g.revoked: uint64(roleBit(RoleMember)),
		g.v2RelayV1Member: uint64(roleBit(RoleRelay)),
	} {
		adm := v.add(t, v.admin, Draft{Kind: KindAdmit, Arg: bits, F: [][]byte{[]byte(id), []byte("n"), []byte("p1")}})
		if id == g.revoked {
			revAdm = adm
		}
	}
	v.add(t, v.admin, Draft{Kind: KindRevokeNode, F: [][]byte{[]byte(g.revoked), hashOf(revAdm)}})
	g.p = NewPolicy(randomID(t), Network{ID: "acme"}, l1)
	g.p.v2 = v.log
	out["v2"] = g
	return out
}

// A repository goes to a node with the member role only: a relay-only node, one with relay
// and bootstrap, a client (phone), a revoked or expired member, a disabled peer-list entry and
// a stranger are refused. v2 decides first: a node it names relay-only is refused although v1
// says member.
func TestSharesAllowsNodeNeedsMemberRole(t *testing.T) {
	s := NewShares([]Network{{ID: "acme", Share: []Share{{Repo: "example.com/acme/*", Access: "read"}}}, {ID: "other", Share: []Share{{Repo: "example.com/acme/*", Access: "read"}}}})
	if err := s.SetNever([]string{"example.com/acme/secret"}); err != nil {
		t.Fatal(err)
	}
	const repo = "example.com/acme/lib"
	for name, f := range nodeFixtures(t) {
		rows := map[string]struct {
			id   peer.ID
			want bool
		}{
			"member": {f.member, true}, "relay": {f.relay, false}, "relay+bootstrap": {f.relayBoot, false},
			"client": {f.client, false}, "revoked": {f.revoked, false}, "outsider": {f.outside, false},
		}
		if name == "v1" {
			rows["expired"] = struct {
				id   peer.ID
				want bool
			}{f.expired, false}
			rows["disabled"] = struct {
				id   peer.ID
				want bool
			}{f.disabled, false}
		} else {
			rows["v2 relay-only, v1 member"] = struct {
				id   peer.ID
				want bool
			}{f.v2RelayV1Member, false}
		}
		for who, c := range rows {
			if got := s.AllowsNode(f.p, c.id, repo, AccessRead); got != c.want {
				t.Errorf("%s %s: AllowsNode = %v, want %v", name, who, got, c.want)
			}
		}
		if s.AllowsNode(f.p, f.member, "example.com/other/x", AccessRead) {
			t.Errorf("%s: a member got a repository that is not shared", name)
		}
		if s.AllowsNode(f.p, f.member, "example.com/acme/secret", AccessRead) {
			t.Errorf("%s: a member got a never_share repository", name)
		}
		if s.AllowsNode(f.p, f.member, repo, AccessRun) {
			t.Errorf("%s: a member got run access on a read share", name)
		}
		if s.AllowsNode(nil, f.member, repo, AccessRead) {
			t.Errorf("%s: a nil policy allowed", name)
		}
	}
}

// The share list asked is the policy's own network's: another network's share does not open a
// repository for this one, and the policy cannot be asked about another network.
func TestSharesAllowsNodeUsesThePolicysNetwork(t *testing.T) {
	s := NewShares([]Network{{ID: "acme"}, {ID: "other", Share: []Share{{Repo: "example.com/acme/*", Access: "read"}}}})
	for name, f := range nodeFixtures(t) {
		if s.AllowsNode(f.p, f.member, "example.com/acme/lib", AccessRead) {
			t.Errorf("%s: network other's share opened a repository for network acme", name)
		}
		if f.p.network != "acme" {
			t.Errorf("%s: policy network %q", name, f.p.network)
		}
	}
}

// Every stream protocol the node registers is listed in StreamProtos; one that serves
// repository data can only be registered by serveRepos, whose handler is given AllowsNode and
// nothing else; no other call registers a handler.
func TestStreamProtosAreListedAndGated(t *testing.T) {
	seen := map[string]bool{}
	for _, sp := range StreamProtos {
		if seen[sp.Name] {
			t.Errorf("%s is listed twice", sp.Name)
		}
		seen[sp.Name] = true
	}
	for _, want := range []string{"members", "join", "removal", "revoked", PhoneProtoName, "authority", "lease", "cosign"} {
		if !seen[want] {
			t.Errorf("registered protocol %s is not in StreamProtos", want)
		}
	}
	mustPanic := func(what string, f func()) {
		defer func() {
			if recover() == nil {
				t.Errorf("%s did not panic", what)
			}
		}()
		f()
	}
	mustPanic("an unlisted protocol", func() { ServeStream(nil, "acme", "unlisted", nil) })
	for _, sp := range StreamProtos {
		if sp.ServesRepos {
			mustPanic(sp.Name+" through ServeStream", func() { ServeStream(nil, "acme", sp.Name, nil) })
		} else {
			mustPanic(sp.Name+" through serveRepos", func() { serveRepos(nil, nil, nil, "acme", sp.Name, nil) })
		}
	}
	// Nothing but the three helpers in sync.go registers a handler anywhere in the module (RFC 0008,
	// 2026-12-17), and nothing outside src/p2p imports gostream.
	var inSync int
	for _, r := range streamRegistrations(t, "../..") {
		switch {
		case r.imp && strings.HasPrefix(r.file, "src/p2p/"):
		case r.imp:
			t.Errorf("gostream imported outside src/p2p: %s:%d: %s", r.file, r.line, r.text)
		case r.file == "src/p2p/sync.go":
			inSync++
		default:
			t.Errorf("stream handler registered outside ServeStream, ListenStream and serveRepos: %s:%d: %s", r.file, r.line, r.text)
		}
	}
	if inSync != 3 {
		t.Errorf("%d registrations in sync.go, want the three (ServeStream, ListenStream, serveRepos)", inSync)
	}
}

// The scan finds every registration path, in any package and file of the module (src, cli,
// entrypoint), and skips tests, comments, the SDK, vendored and generated code.
func TestStreamRegistrationScanSeesEveryPath(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("src/a/a.go", "package a\nfunc f() {\n\th.SetStreamHandler(p, fn)\n}\n")
	write("src/b/deep/b.go", "package b\nfunc f() {\n\th.SetStreamHandlerMatch(p, m, fn)\n}\n")
	write("src/c/c.go", "package c\nfunc f() {\n\tgostream.Listen(h, p)\n}\n")
	write("cli/x.go", "package cli\nfunc f() {\n\th.SetStreamHandler(p, fn)\n}\n")
	write("entrypoint/guest/g.go", "package main\nfunc main() {\n\th.SetStreamHandler(p, fn)\n}\n")
	write("src/m/m.go", "package m\nfunc f() {\n\th.Mux().AddHandler(p, fn)\n\th.Mux().AddHandlerWithFunc(p, m, fn)\n}\n")
	write("src/i/i.go", "package i\nimport gs \"github.com/libp2p/go-libp2p/p2p/net/gostream\"\nfunc f() { gs.Listen(h, p) }\n")
	write("src/v/v.go", "package v\nfunc f() {\n\treg := h.SetStreamHandler\n\tvar x func()\n\tx = y.SetStreamHandler\n}\n")
	write("src/d/d_test.go", "package d\nfunc f() {\n\th.SetStreamHandler(p, fn)\n}\n")
	write("src/e/e.go", "package e\n// h.SetStreamHandler(p, fn) is a comment\nfunc f() { gostream.Dial(c, h, id, p) }\n")
	write("sdk/go/s.go", "package s\nfunc f() {\n\th.SetStreamHandler(p, fn)\n}\n")
	write("vendor/v/v.go", "package v\nfunc f() {\n\th.SetStreamHandler(p, fn)\n}\n")
	write("src/g/x.pb.go", "package g\nfunc f() {\n\th.SetStreamHandler(p, fn)\n}\n")
	write("src/gen/g.go", "package gen\nfunc f() {\n\th.SetStreamHandler(p, fn)\n}\n")
	got := map[string]bool{}
	for _, r := range streamRegistrations(t, dir) {
		got[fmt.Sprintf("%s:%d", r.file, r.line)] = true
	}
	want := map[string]bool{
		"src/a/a.go:3": true, "src/b/deep/b.go:3": true, "src/c/c.go:3": true,
		"cli/x.go:3": true, "entrypoint/guest/g.go:3": true,
		"src/m/m.go:3": true, "src/m/m.go:4": true,
		"src/i/i.go:2": true, "src/v/v.go:3": true, "src/v/v.go:5": true,
	}
	for k := range want {
		if !got[k] {
			t.Errorf("scan missed %s (found %v)", k, got)
		}
	}
	for k := range got {
		if !want[k] {
			t.Errorf("scan reported %s, which it must skip (want %v)", k, want)
		}
	}
}

type streamRegistration struct {
	file string // slash path relative to the scan root
	line int
	text string
	imp  bool // an import of gostream, not a registration call
}

// A registration is any use of SetStreamHandler or SetStreamHandlerMatch (a call or a method
// value), gostream.Listen, or a protocol-mux AddHandler; the import of gostream is listed on its own
// so an alias (gs.Listen) cannot hide.
var (
	streamRegistrationRE = regexp.MustCompile(`\.SetStreamHandler(Match)?\b|\bgostream\.Listen\(|\.AddHandler(WithFunc)?\(`)
	gostreamImportRE     = regexp.MustCompile(`"github.com/libp2p/go-libp2p/p2p/net/gostream"`)
	// Directories the scan does not enter: the SDK, vendored and third-party code, the UI, the
	// docs and tests' data, generated code, and dot directories.
	scanSkipDirs = map[string]bool{"sdk": true, "vendor": true, "third_party": true, "node_modules": true, "ui": true, "atlas": true, "docs": true, "testdata": true, "gen": true, "generated": true}
)

// streamRegistrations lists every registration under root, in every non-test, non-generated .go
// file of the module.
func streamRegistrations(t *testing.T, root string) []streamRegistration {
	t.Helper()
	var out []streamRegistration
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if path != root && (scanSkipDirs[name] || strings.HasPrefix(name, ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || strings.HasSuffix(name, ".pb.go") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		for i, ln := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(strings.TrimSpace(ln), "//") {
				continue
			}
			if streamRegistrationRE.MatchString(ln) {
				out = append(out, streamRegistration{rel, i + 1, strings.TrimSpace(ln), false})
			}
			if gostreamImportRE.MatchString(ln) {
				out = append(out, streamRegistration{rel, i + 1, strings.TrimSpace(ln), true})
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func BenchmarkSharesAllowsNode(b *testing.B) {
	s := NewShares([]Network{{ID: "acme", Share: []Share{{Repo: "example.com/acme/*", Access: "read"}}}})
	for name, f := range nodeFixtures(b) {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				s.AllowsNode(f.p, f.member, "example.com/acme/lib", AccessRead)
			}
		})
	}
}

// TestBarredTrimsGit: an id given as free text is compared without .git too.
func TestBarredTrimsGit(t *testing.T) {
	s := NewShares(nil)
	if err := s.SetNever([]string{"github.com/acme/secret"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"github.com/acme/secret", "github.com/acme/secret.git", "github.com/acme/secret.git/"} {
		if !s.Barred(id) {
			t.Errorf("Barred(%q) = false", id)
		}
	}
	if s.Barred("github.com/acme/other.git") {
		t.Error("another repository is barred")
	}
}

// A never_share entry for a local folder matches its key with and without the git directory,
// on either side.
func TestBarredGitDirectory(t *testing.T) {
	const dir = "file:/repos/probe"
	for _, entry := range []string{dir, dir + "/", dir + "/.git", dir + ".git"} {
		s := NewShares(nil)
		if err := s.SetNever([]string{entry}); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{dir, dir + "/.git", dir + "/.GIT", dir + ".git"} {
			if !s.Barred(key) {
				t.Errorf("entry %q does not bar %q", entry, key)
			}
		}
		for _, key := range []string{dir + "-2", "file:/repos", "file:/repos/other/.git", ""} {
			if s.Barred(key) {
				t.Errorf("entry %q bars %q", entry, key)
			}
		}
	}
	for glob, want := range map[string]bool{"file:/repos/*/.git": true, "file:/repos/*.git": false, "*.git": false} {
		s := NewShares(nil)
		if err := s.SetNever([]string{glob}); err != nil {
			t.Fatal(err)
		}
		if got := s.Barred(dir); got != want {
			t.Errorf("entry %q bars %q = %v, want %v", glob, dir, got, want)
		}
	}
}

func TestUnmatchedNever(t *testing.T) {
	s := NewShares(nil)
	if err := s.SetNever([]string{"file:/repos/probe", "github.com/acme/*", "github.com/nobody/here"}); err != nil {
		t.Fatal(err)
	}
	keys := []string{"file:/repos/probe/.git", "github.com/acme/app"}
	got := s.Unmatched(func(_ string, match func(string) bool) bool { return slices.ContainsFunc(keys, match) })
	if !slices.Equal(got, []string{"github.com/nobody/here"}) {
		t.Errorf("unmatched = %q", got)
	}
}

// BenchmarkSharesBarred is the check of one repository key that no entry bars: a remote
// repository, and a local one whose key ends in its git directory.
func BenchmarkSharesBarred(b *testing.B) {
	s := NewShares(nil)
	_ = s.SetNever([]string{"example.com/closed/*", "file:/repos/closed/.git"})
	for name, key := range map[string]string{"remote": "example.com/team/app", "local": "file:/repos/app/.git"} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if s.Barred(key) {
					b.Fatal("barred")
				}
			}
		})
	}
}

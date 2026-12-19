package cli

import (
	"bytes"
	"crypto/ed25519"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/lake/lakedir"
	"github.com/inorbithr/ahto/src/p2p"
)

// revokeFixture is a raw log entry that revokes the tagged key (KindRevokeCredential, field 0),
// framed as the entries file keeps it. It is unsigned: keyRevoke reads entries, it does not
// check them (the gateway does).
func revokeFixture(index uint64, tagged []byte) []byte {
	b := make([]byte, 68)
	b[0], b[1] = 2, p2p.KindRevokeCredential
	binary.BigEndian.PutUint64(b[3:], index)
	binary.BigEndian.PutUint64(b[11:], 1765929600)
	b[67] = 1
	b = binary.BigEndian.AppendUint16(b, uint16(len(tagged)))
	b = append(b, tagged...)
	b = append(b, p2p.KeyEd25519)
	b = append(b, make([]byte, 32+64)...)
	return p2p.AppendFrame(nil, b)
}

// A doctor fixture: a node whose own key is revoked on its log, an owner key file that is
// live, and a Claude Code config with a container helper on the node key, a container helper
// on a member credential, a relay and a server that is not ahto's.
// doctorFixture is the node of the doctor fixture: its own key revoked on its log (entry 7), and
// a Claude Code config that points at the paths described above. It returns the settings, the
// log's entries file, the owner key file and Claude Code's config file.
func doctorFixture(t *testing.T) (cfg Settings, entries, ownerFile, claude string) {
	t.Helper()
	dir := t.TempDir()
	cfg.P2P.Dir, cfg.P2P.Networks = dir, []p2p.Network{{ID: "acme"}}
	n, err := cfg.P2P.Network("")
	if err != nil {
		t.Fatal(err)
	}
	nk, _, err := p2p.LoadEd25519(cfg.P2P.KeyPath(n), true)
	if err != nil {
		t.Fatal(err)
	}
	ownerFile = filepath.Join(dir, "owner.key")
	if _, _, err := p2p.LoadKey(ownerFile, true); err != nil {
		t.Fatal(err)
	}
	entries = filepath.Join(cfg.P2P.AuthorityDir(n), "raft", "entries")
	if err := os.MkdirAll(filepath.Dir(entries), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entries, revokeFixture(7, p2p.TagEd25519([]byte(nk.Public().(ed25519.PublicKey)))), 0o600); err != nil {
		t.Fatal(err)
	}
	claude = filepath.Join(dir, ".claude.json")
	cj := `{"mcpServers":{
	  "ahto":{"type":"http","url":"http://127.0.0.1:8088/mcp","headersHelper":"docker exec -u ahto ahto ahto mcp-headers --listen 127.0.0.1:8088"},
	  "ahto-agent":{"type":"http","url":"http://127.0.0.1:8088/mcp?tools=core","headersHelper":"docker exec -u ahto ahto ahto mcp-headers --listen 127.0.0.1:8088 --member"},
	  "ahto-relay":{"command":"docker","args":["exec","-i","-u","ahto","ahto","ahto","mcp-proxy","--url","http://127.0.0.1:8088/mcp","--member"]},
	  "other":{"type":"http","url":"https://example.com/mcp","headers":{"Authorization":"Bearer SECRET-TOKEN"}}}}`
	if err := os.WriteFile(claude, []byte(cj), 0o600); err != nil {
		t.Fatal(err)
	}
	return cfg, entries, ownerFile, claude
}

// fixtureRunner answers a container: the node key revoked, a member credential live.
func fixtureRunner(asked *[]string) func(argv []string) ([]byte, error) {
	return func(argv []string) ([]byte, error) {
		if asked != nil {
			*asked = append(*asked, strings.Join(argv, " "))
		}
		r := keyReport{Fingerprint: "aaaa-bbbb-cccc-dddd", Source: "the node key", Node: true, State: "revoked", Entry: 7, Time: "2025-12-17T00:00:00Z"}
		if argv[len(argv)-1] == "member" {
			r = keyReport{Fingerprint: "1111-2222-3333-4444", Source: "agent credential member", State: "live"}
		}
		return json.Marshal(r)
	}
}

func TestDoctorListsEverySignInPath(t *testing.T) {
	cfg, entries, ownerFile, claude := doctorFixture(t)
	var asked []string
	sd := &signinDoctor{cfg: cfg, claudeJSON: claude, run: fixtureRunner(&asked)}
	got := map[string]check{}
	var all strings.Builder
	for _, c := range sd.checks() {
		got[c.Name] = c
		all.WriteString(c.Name + " | " + string(c.Level) + " | " + c.Message + "\n")
	}
	t.Log("\n" + all.String())
	if strings.Contains(all.String(), "SECRET-TOKEN") || strings.Contains(all.String(), "example.com") {
		t.Errorf("doctor printed a server that is not ahto's or a header:\n%s", all.String())
	}
	host := got["sign-in: host CLI"]
	if host.Level != git.CheckError || !strings.Contains(host.Message, "revoked at log entry 7") || !strings.Contains(host.Message, "identity.owner_key_file") {
		t.Errorf("host CLI on a revoked node key: %+v", host)
	}
	const url = "http://127.0.0.1:8088/mcp"
	node := got["sign-in: MCP entry ahto (user) "+url]
	if node.Level != git.CheckError || !strings.Contains(node.Message, "revoked at log entry 7") ||
		!strings.Contains(node.Message, "ahto setup --identity on --agent claude --agent-role tasks --mcp-url "+url+" --gateway-peer ") ||
		strings.Contains(node.Message, "--helper-prefix") {
		t.Errorf("the entry on the node key: %+v", node)
	}
	if c := got["sign-in: MCP entry ahto-agent (user) "+url+"?tools=core"]; c.Level != git.CheckOK || !strings.Contains(c.Message, "key 1111-2222-3333-4444") || !strings.Contains(c.Message, "live") {
		t.Errorf("the entry on a member credential: %+v", c)
	}
	if c := got["sign-in: relay ahto-relay (user) "+url]; c.Level != git.CheckOK || !strings.Contains(c.Message, "live") {
		t.Errorf("the relay on a member credential: %+v", c)
	}
	if c := got["sign-in: container CLI via docker exec -u ahto ahto"]; c.Level != git.CheckError {
		t.Errorf("the container CLI: %+v", c)
	}
	// One question per prefix and role, not per entry.
	if len(asked) != 2 {
		t.Errorf("asked the container %d times: %q", len(asked), asked)
	}

	// With a key of the owner's own named, and the node key live on the log, the host is fine
	// and the node key is not flagged on the command line.
	if err := os.Remove(entries); err != nil {
		t.Fatal(err)
	}
	cfg.Identity.OwnerKeyFile = ownerFile
	sd = &signinDoctor{cfg: cfg}
	if c := sd.line("sign-in: host CLI", nil, "owner", "", true); c.Level != git.CheckOK || !strings.Contains(c.Message, "identity.owner_key_file") || strings.Contains(c.Message, "revoked") {
		t.Errorf("host CLI on its own key: %+v", c)
	}
	cfg.Identity.OwnerKeyFile = ""
	sd = &signinDoctor{cfg: cfg}
	if c := sd.line("sign-in: host CLI", nil, "owner", "", true); c.Level != git.CheckOK || !strings.Contains(c.Message, "node key") {
		t.Errorf("host CLI on a live node key: %+v", c)
	}
}

// --key-of is what a --helper-prefix doctor asks: the report as JSON, with no key in it.
func TestDoctorKeyOfPrintsAReport(t *testing.T) {
	dir := t.TempDir()
	var cfg Settings
	cfg.P2P.Dir, cfg.P2P.Networks = dir, []p2p.Network{{ID: "acme"}}
	n, _ := cfg.P2P.Network("")
	if _, _, err := p2p.LoadKey(cfg.P2P.KeyPath(n), true); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	root := &ucli.Command{Name: "ahto", Writer: &out, ErrWriter: &bytes.Buffer{}, Commands: []*ucli.Command{DoctorCommand()}}
	if err := root.Run(config.WithContext(t.Context(), cfg), []string{"ahto", "doctor", "--key-of", "owner"}); err != nil {
		t.Fatal(err)
	}
	var r keyReport
	if err := json.Unmarshal(out.Bytes(), &r); err != nil || r.Fingerprint == "" || !r.Node || r.State != "unknown" {
		t.Fatalf("report %+v (%v) from %s", r, err, out.String())
	}
}

// A refused helper in a fixture server: the unauthenticated tool result the gateway gives a
// session it does not know and a 401 or 403 are refusals, a working session is not, and a
// helper that fails to run is reported, never taken for a refusal.
func TestHandshakeHelper(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("ahto-session") != "good" {
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"isError":true,"content":[{"type":"text","text":"{\"code\":\"unauthenticated\",\"message\":\"sign in first\"}"}]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"tools":[]}}`))
	}))
	defer srv.Close()
	sh := func(script string) []string { return []string{"sh", "-c", script} }
	if err := handshakeHelper(srv.URL+"/mcp", sh(`echo '{"ahto-session":"good"}'`)); err != nil {
		t.Errorf("a working helper: %v", err)
	}
	if err := handshakeHelper(srv.URL+"/mcp", sh(`echo '{"ahto-session":"revoked"}'`)); !errors.Is(err, errHelperRefused) {
		t.Errorf("an unauthenticated result: %v", err)
	}
	if err := handshakeHelper(srv.URL+"/mcp", sh(`exit 1`)); !errors.Is(err, errHelperFailed) || errors.Is(err, errHelperRefused) {
		t.Errorf("a helper that fails to run is no refusal: %v", err)
	}
	denied := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", http.StatusForbidden) }))
	defer denied.Close()
	if err := handshakeHelper(denied.URL+"/mcp", sh(`echo '{"ahto-session":"x"}'`)); !errors.Is(err, errHelperRefused) {
		t.Errorf("a 403 from the gateway: %v", err)
	}
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "boom", http.StatusInternalServerError) }))
	defer broken.Close()
	if err := handshakeHelper(broken.URL+"/mcp", sh(`echo '{"ahto-session":"x"}'`)); err == nil || errors.Is(err, errHelperRefused) {
		t.Errorf("a 500 is no refusal: %v", err)
	}
}

// Doctor tries each entry's helper: a gateway that refuses it is a failure, one that does not
// run is a warning.
func TestDoctorTriesTheEntryHelpers(t *testing.T) {
	dir := t.TempDir()
	claude := filepath.Join(dir, ".claude.json")
	cj := `{"mcpServers":{"ahto":{"type":"http","url":"http://127.0.0.1:8088/mcp","headersHelper":"/bin/ahto mcp-headers --listen 127.0.0.1:8088 --member"}}}`
	if err := os.WriteFile(claude, []byte(cj), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		err   error
		level git.CheckLevel
		said  string
	}{
		{nil, git.CheckOK, ""},
		{errHelperRefused, git.CheckError, "the gateway refuses its helper"},
		{errHelperFailed, git.CheckWarn, "its helper did not run"},
	} {
		sd := &signinDoctor{cfg: Settings{}, claudeJSON: claude, handshake: func(string, []string) error { return tc.err }}
		var got check
		for _, c := range sd.checks() {
			if strings.HasPrefix(c.Name, "sign-in: MCP entry") {
				got = c
			}
		}
		if got.Level != tc.level || !strings.Contains(got.Message, tc.said) {
			t.Errorf("%v: %+v", tc.err, got)
		}
	}
}

// The fix line for an entry on a revoked key moves it to an agent key (setup, not a
// --helper-prefix, which would read the revoked key again), in the entry's own role, and names
// --gateway-peer only when no agent key is kept on this machine.
func TestDoctorFixMovesAnEntryToAnAgentKey(t *testing.T) {
	cfg, _, _, _ := doctorFixture(t)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	const url = "http://127.0.0.1:8088/mcp?tools=core+task"
	sd := &signinDoctor{cfg: cfg}
	got, hint := sd.fix(strings.Fields("docker exec ahto"), "owner", url, false)
	if want := "fix: ahto setup --identity on --agent claude --agent-role tasks --mcp-url " + shellQuote(url) + " --gateway-peer PEER_ID"; got != want {
		t.Errorf("no agent key kept: %q, want %q", got, want)
	}
	if strings.ContainsAny(got, "\n#") || !strings.HasPrefix(hint, "replace PEER_ID with ") || strings.Contains(hint, "#") {
		t.Errorf("the command is not alone, or the hint is a comment: %q, %q", got, hint)
	}
	// The path's fix field holds the command alone; the message carries the hint on its own line.
	line := sd.line("x", nil, "owner", url, false)
	if strings.ContainsAny(line.Fix, "\n#") || !strings.HasSuffix(line.Fix, " --gateway-peer PEER_ID") || !strings.Contains(line.Message, " --gateway-peer PEER_ID\n"+hint) {
		t.Errorf("fix %q, message %q", line.Fix, line.Message)
	}
	path := lakedir.AgentKey("member")
	if path == "" {
		t.Skip("no data folder")
	}
	if _, _, err := p2p.LoadEd25519(path, true); err != nil {
		t.Fatal(err)
	}
	got, hint = sd.fix(strings.Fields("docker exec ahto"), "member", url, false)
	if want := "fix: ahto setup --identity on --agent claude --agent-role member --mcp-url " + shellQuote(url); got != want || hint != "" {
		t.Errorf("an agent key kept: %q, %q, want %q and no hint", got, hint, want)
	}
}

// A tasks key that setup kept at hostAgentKeyFile (the config folder, named after the gateway
// and the role) is reported as kept, not "not made yet".
func TestDoctorSeesTheKeyFileSetupKept(t *testing.T) {
	cfg, _, _, _ := doctorFixture(t)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	const url = "http://127.0.0.1:8088/mcp?tools=core+task"
	sd := &signinDoctor{cfg: cfg}
	if r, err := sd.report(nil, "tasks", url); err != nil || !strings.Contains(r.Source, "not made yet") {
		t.Fatalf("before the key exists: %+v %v", r, err)
	}
	g, _ := identity.ParseAgentGrants("tasks")
	file, err := hostAgentKeyFile(gatewayBaseOf(cfg, "127.0.0.1:8088"), &g)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p2p.LoadEd25519(file, true); err != nil {
		t.Fatal(err)
	}
	sd = &signinDoctor{cfg: cfg}
	r, err := sd.report(nil, "tasks", url)
	if err != nil || strings.Contains(r.Source, "not made yet") || r.File != file || r.Fingerprint == "" {
		t.Errorf("a kept key at %s: %+v %v", file, r, err)
	}
	if sd.line("x", nil, "tasks", url, false).Reason == "not_made" {
		t.Error("the entry line still says the credential is not made")
	}
}

// A role read from a stored helper is quoted, and escape bytes are cleaned, in the fix line.
func TestDoctorFixQuotesAndCleansTheRole(t *testing.T) {
	cfg, _, _, _ := doctorFixture(t)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	sd := &signinDoctor{cfg: cfg}
	for _, role := range []string{";id", "$(id)", "a\x1b[31mb"} {
		for _, url := range []string{"http://127.0.0.1:8088/mcp", ""} {
			got, _ := sd.fix(nil, role, url, false)
			if strings.ContainsRune(got, 0x1b) || strings.Contains(got, " ;id") || strings.Contains(got, " $(id)") {
				t.Errorf("role %q url %q: %q", role, url, got)
			}
			if role != "a\x1b[31mb" && !strings.Contains(got, "'"+role+"'") {
				t.Errorf("role %q is not quoted: %q", role, got)
			}
		}
	}
}

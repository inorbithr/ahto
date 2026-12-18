package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ucli "github.com/urfave/cli/v3"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/protocol"
)

// A tester's one line: `ahto identity join --url --invite` with no --key makes the config
// folder (0700), the key <host>.key and the session <host>.session (0600), prints no secret
// unless --print, refuses an existing key without --force, and refuses a symlinked or loose
// folder; `login` uses the same files; `identity session`, `mcp-headers --url` and `mcp-proxy
// --url` read the kept session and sign in again with the key when the gateway ended it
// (issue 1826, 2026-12-18).
func TestIdentityJoinDefaults(t *testing.T) {
	serveIdentity(t, false, true, func(ctx context.Context, m *member, h http.Handler) {
		srv := httptest.NewServer(h)
		defer srv.Close()
		run := func(args ...string) (stdout, stderr string, err error) {
			var out, errw bytes.Buffer
			root := &ucli.Command{Name: "ahto", Writer: &out, ErrWriter: &errw, Commands: []*ucli.Command{IdentityCommand()}}
			err = root.Run(ctx, append([]string{"ahto"}, args...))
			return out.String(), errw.String(), err
		}
		aud, err := identity.AudienceHTTP(ctx, srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		admin, err := identity.SignInHTTP(ctx, srv.URL, m.key, "", aud)
		if err != nil {
			t.Fatal(err)
		}
		invite := func() string {
			t.Helper()
			var inv identityv1.CreateInviteResponse
			if _, err := identity.CallJSON(ctx, http.MethodPost, srv.URL+"/v1/identity/invites", admin, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER}, &inv); err != nil {
				t.Fatal(err)
			}
			return inv.GetToken()
		}
		opens := func(secret string) bool {
			var got identityv1.GetSessionResponse
			_, err := identity.CallJSON(ctx, http.MethodGet, srv.URL+"/v1/identity/session", secret, nil, &got)
			return err == nil && got.GetPerson().GetId() != ""
		}

		// --code is 6 digits, checked before anything is made or sent, and never echoed.
		if _, _, err := run("identity", "join", "--url", srv.URL, "--invite", "x", "--code", "12a456"); err == nil || strings.Contains(err.Error(), "12a456") {
			t.Fatalf("join with a bad code: %v", err)
		}

		// A symlinked config folder is refused before anything is written, and so is one others can write.
		real := t.TempDir()
		cfg := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", cfg)
		if err := os.Symlink(real, filepath.Join(cfg, "ahto")); err != nil {
			t.Fatal(err)
		}
		if _, _, err := run("identity", "join", "--url", srv.URL, "--invite", "x"); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("join through a symlinked config folder: %v", err)
		}
		if es, _ := os.ReadDir(real); len(es) != 0 {
			t.Fatalf("a symlinked folder got files: %v", es)
		}
		_ = os.Remove(filepath.Join(cfg, "ahto"))
		if err := os.Mkdir(filepath.Join(cfg, "ahto"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Join(cfg, "ahto"), 0o777); err != nil {
			t.Fatal(err)
		}
		if _, _, err := run("identity", "join", "--url", srv.URL, "--invite", "x"); err == nil || !strings.Contains(err.Error(), "written by others") {
			t.Fatalf("join into a folder others can write: %v", err)
		}
		if err := os.Remove(filepath.Join(cfg, "ahto")); err != nil {
			t.Fatal(err)
		}

		// The default join: the folder, the key, the peer and the session; nothing secret printed.
		u, _ := url.Parse(srv.URL)
		name := u.Hostname() + "_" + u.Port()
		dir := filepath.Join(cfg, "ahto")
		key := filepath.Join(dir, name+".key")
		out, errText, err := run("identity", "join", "--url", srv.URL, "--invite", invite())
		if err != nil {
			t.Fatalf("join: %v\n%s", err, errText)
		}
		mode := func(path string) os.FileMode {
			t.Helper()
			fi, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			return fi.Mode().Perm()
		}
		if mode(dir) != 0o700 || mode(key) != 0o600 || mode(key+".peer") != 0o600 || mode(identity.SessionFile(key)) != 0o600 {
			t.Fatalf("modes: dir %v key %v peer %v session %v", mode(dir), mode(key), mode(key+".peer"), mode(identity.SessionFile(key)))
		}
		kept, ok, err := identity.LoadSession(key)
		if err != nil || !ok || !opens(kept) {
			t.Fatalf("the kept session: %v %v", ok, err)
		}
		if out != "" || strings.Contains(errText, kept) {
			t.Fatalf("the secret was shown: stdout %q stderr %q", out, errText)
		}
		// An existing key is refused without --force and left alone.
		before, _ := os.ReadFile(key)
		if _, _, err := run("identity", "join", "--url", srv.URL, "--invite", invite()); err == nil || !strings.Contains(err.Error(), "--force") {
			t.Fatalf("join over the default key: %v", err)
		}
		if after, _ := os.ReadFile(key); !bytes.Equal(before, after) {
			t.Fatal("the default key was overwritten without --force")
		}

		// identity session prints the kept secret alone; a loose file is refused.
		if out, _, err := run("identity", "session", "--url", srv.URL+"/"); err != nil || strings.TrimSpace(out) != kept {
			t.Fatalf("identity session: %q %v", out, err)
		}
		// login uses the defaults: a new session is kept, nothing printed; --print prints it.
		out, errText, err = run("identity", "login", "--url", srv.URL)
		if err != nil || out != "" {
			t.Fatalf("login: %q %q %v", out, errText, err)
		}
		again, _, _ := identity.LoadSession(key)
		if again == "" || again == kept || !opens(again) || strings.Contains(errText, again) {
			t.Fatalf("login kept %q (was %q)", again, kept)
		}
		out, _, err = run("identity", "login", "--url", srv.URL, "--print")
		printed := strings.TrimSpace(out)
		if kept2, _, _ := identity.LoadSession(key); err != nil || printed == "" || printed != kept2 || !opens(printed) {
			t.Fatalf("login --print: %q %v", out, err)
		}
		// An explicit --key keeps its old way: the secret on stdout, no session kept.
		explicit := filepath.Join(t.TempDir(), "x.key")
		if out, _, err := run("identity", "join", "--url", srv.URL, "--invite", invite(), "--key", explicit); err != nil || !opens(strings.TrimSpace(out)) {
			t.Fatalf("join --key: %q %v", out, err)
		}
		if _, err := os.Stat(identity.SessionFile(explicit)); err == nil {
			t.Fatal("--key kept a session file")
		}

		// mcp-headers --url: the kept session while the gateway knows it; a new one, signed in with the key and kept, when it does not.
		hdr := func() string {
			t.Helper()
			var out bytes.Buffer
			cmd := MCPHeadersCommand()
			cmd.Writer = &out
			err := cmd.Run(t.Context(), []string{"mcp-headers", "--url", srv.URL + "/mcp?tools=core"})
			if err != nil {
				t.Fatal(err)
			}
			return out.String()
		}
		cur, _, _ := identity.LoadSession(key)
		if got := hdr(); !strings.Contains(got, `"`+protocol.SessionHeader+`":"`+cur+`"`) {
			t.Fatalf("mcp-headers %q, want the kept session", got)
		}
		if err := os.WriteFile(identity.SessionFile(key), []byte("ended\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := hdr(); strings.Contains(got, "ended") || !strings.Contains(got, protocol.SessionHeader) {
			t.Fatalf("mcp-headers after the session ended: %q", got)
		}
		if renewed, _, _ := identity.LoadSession(key); renewed == "ended" || !opens(renewed) {
			t.Fatalf("the new session was not kept: %q", renewed)
		}
		// A loose session file is refused, never read.
		if err := os.Chmod(identity.SessionFile(key), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := run("identity", "session", "--url", srv.URL); err == nil {
			t.Fatal("a world-readable session file was read")
		}
		if err := os.Chmod(identity.SessionFile(key), 0o600); err != nil {
			t.Fatal(err)
		}

		// A remote host with no kept key gets the way to join, from both commands.
		var nokey bytes.Buffer
		nk := MCPHeadersCommand()
		nk.Writer = &nokey
		if err := nk.Run(t.Context(), []string{"mcp-headers", "--url", "https://Nokey.Example/mcp"}); err == nil || !strings.Contains(err.Error(), "no key for Nokey.Example: run `ahto identity join --url https://Nokey.Example --invite <token>`") {
			t.Fatalf("mcp-headers with no key: %v", err)
		}
		np := MCPProxyCommand()
		np.Reader, np.Writer = strings.NewReader(""), &nokey
		if err := np.Run(t.Context(), []string{"mcp-proxy", "--url", "https://nokey.example/mcp"}); err == nil || !strings.Contains(err.Error(), "no key for nokey.example") {
			t.Fatalf("mcp-proxy with no key: %v", err)
		}

		// mcp-proxy --url uses the kept session with no typed secret, and signs in again when the gateway refuses it.
		mcp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasPrefix(r.URL.Path, "/mcp") {
				h.ServeHTTP(w, r)
				return
			}
			if !opens(r.Header.Get(protocol.SessionHeader)) {
				http.Error(w, "sign in first", http.StatusUnauthorized)
				return
			}
			toolsAnswer("a")(w, r)
		}))
		defer mcp.Close()
		// The proxy's URL is the gateway's host: send the MCP path to the test gateway through its own address.
		mcpKey := filepath.Join(dir, mustHostName(t, mcp.URL)+".key")
		keyBytes, _ := os.ReadFile(key)
		peerBytes, _ := os.ReadFile(key + ".peer")
		if err := os.WriteFile(mcpKey, keyBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(mcpKey+".peer", peerBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(identity.SessionFile(mcpKey), []byte("ended\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		in, w := io.Pipe()
		var got safeBuf
		cmd := MCPProxyCommand()
		cmd.Reader, cmd.Writer = in, &got
		done := make(chan error, 1)
		go func() { done <- cmd.Run(t.Context(), []string{"mcp-proxy", "--url", mcp.URL + "/mcp"}) }()
		go func() { _, _ = io.WriteString(w, proxyCall) }()
		go func() {
			if err := <-done; err != nil {
				t.Errorf("mcp-proxy: %v", err)
			}
			_ = w.Close()
			done <- nil
		}()
		waitFor(t, "the proxy's answer", func() bool { return strings.Contains(got.String(), `"ok":true`) })
		_ = w.Close()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if renewed, _, _ := identity.LoadSession(mcpKey); renewed == "ended" || !opens(renewed) {
			t.Fatalf("the proxy did not keep a new session: %q", renewed)
		}
		// join --force removes the kept session with the key and its .peer, even when the join then fails.
		if _, _, err := run("identity", "join", "--url", srv.URL, "--invite", "not-an-invite", "--force"); err == nil {
			t.Fatal("a wrong invite joined")
		}
		if _, err := os.Stat(identity.SessionFile(key)); err == nil {
			t.Fatal("join --force kept the old session")
		}
	})
}

func mustHostName(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Hostname() + "_" + u.Port()
}

// A join at a gateway that wants the invite's code: --code - reads it from stdin, a missing one is
// asked for on the terminal (replaced here) and the accept is retried with it; the code is never
// printed (a fake gateway, 2026-12-18).
func TestIdentityJoinCode(t *testing.T) {
	var codes []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/identity/signin/challenge":
			_, _ = io.WriteString(w, `{"nonce":"AAAAAAAAAAAAAAAAAAAAAA==","networkFingerprint":"fp","audience":"12D3KooWaud"}`)
		case "/v1/identity/invites/accept":
			b, _ := io.ReadAll(r.Body)
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			c, _ := m["code"].(string)
			codes = append(codes, c)
			if c == "" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"code":"invalid_argument","message":"this invite needs its code"}`)
				return
			}
			_, _ = io.WriteString(w, `{}`)
		default: // the sign-in after the join is not served: the join itself is what is under test
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	run := func(stdin string, args ...string) (string, error) {
		var out, errw bytes.Buffer
		root := &ucli.Command{Name: "ahto", Reader: strings.NewReader(stdin), Writer: &out, ErrWriter: &errw, Commands: []*ucli.Command{IdentityCommand()}}
		err := root.Run(t.Context(), append([]string{"ahto", "identity", "join", "--url", srv.URL, "--invite", "tok", "--key", filepath.Join(t.TempDir(), "k.key")}, args...))
		return out.String() + errw.String(), err
	}
	// --code - reads stdin.
	all, _ := run("246810\n", "--code", "-")
	if len(codes) != 1 || codes[0] != "246810" || strings.Contains(all, "246810") {
		t.Fatalf("--code -: codes %v, output %q", codes, all)
	}
	// No code: the gateway asks, the terminal is read, the accept is retried.
	codes = nil
	old := readCode
	readCode = func() (string, error) { return "135790", nil }
	t.Cleanup(func() { readCode = old })
	all, _ = run("")
	if len(codes) != 2 || codes[0] != "" || codes[1] != "135790" || strings.Contains(all, "135790") {
		t.Fatalf("prompt: codes %v, output %q", codes, all)
	}
	// A bad code is refused before any request.
	codes = nil
	if _, err := run("", "--code", "12"); err == nil || len(codes) != 0 {
		t.Fatalf("short code: %v %v", err, codes)
	}
}

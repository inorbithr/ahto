//go:build unix

package cli

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"go.yaml.in/yaml/v4"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/inorbithr/ahto/src/protocol"
)

// writeCall is one write rpc of the audit in atlas/studies/0036 (ADR 0071): its REST
// route, MCP tool and gRPC method. Every body is empty or minimal: the refusal comes
// before the backend reads the request.
type writeCall struct {
	class, method, path, body, tool, grpc string
}

var remoteWrites = []writeCall{
	{"task sync issues", "POST", "/v1/tasks/sync-issues", `{}`, "task_sync_issues", "/ahto.task.v1.TaskService/SyncIssues"},
	{"task issue create", "POST", "/v1/tasks/x/issue", `{}`, "task_create_task_issue", "/ahto.task.v1.TaskService/CreateTaskIssue"},
	{"function add", "POST", "/v1/functions", `{}`, "function_add", "/ahto.function.v1.FunctionService/Add"},
	{"function call", "POST", "/v1/functions/x/call", `{}`, "function_call", "/ahto.function.v1.FunctionService/Call"},
	{"function remove", "DELETE", "/v1/functions/x", ``, "function_remove", "/ahto.function.v1.FunctionService/Remove"},
	{"repository add", "POST", "/v1/source/repositories", `{}`, "source_add_repository", "/ahto.source.v1.SourceService/AddRepository"},
	{"repository sync", "POST", "/v1/source/repositories/x/sync", `{}`, "source_sync_repository", "/ahto.source.v1.SourceService/SyncRepository"},
	{"repository remove", "DELETE", "/v1/source/repositories/x", ``, "source_remove_repository", "/ahto.source.v1.SourceService/RemoveRepository"},
	{"sync schedule", "PUT", "/v1/source/repositories/x/schedule", `{}`, "source_set_sync_schedule", "/ahto.source.v1.SourceService/SetSyncSchedule"},
	{"task edit", "PATCH", "/v1/tasks/x", `{}`, "task_update_task", "/ahto.task.v1.TaskService/UpdateTask"},
	{"task remove", "DELETE", "/v1/tasks/x", ``, "task_remove_task", "/ahto.task.v1.TaskService/RemoveTask"},
	{"task import", "POST", "/v1/tasks/import", `{}`, "task_import", "/ahto.task.v1.TaskService/Import"},
	{"deps sync", "POST", "/v1/deps/sync", `{}`, "deps_sync_versions", "/ahto.deps.v1.DepsService/SyncVersions"},
	{"advisories sync", "POST", "/v1/security/sync", `{}`, "security_sync_advisories", "/ahto.security.v1.SecurityService/SyncAdvisories"},
}

// peerRemote is the socket address remoteOnly gives every request.
const peerRemote = "192.0.2.7"

// remoteRefusal is the text of the gateway's refusal of a remote write.
const remoteRefusal = "open to the network"

// over makes one call over the surface and returns its error text, "" when it passed
// the gateway gate and reached (and was answered by) the backend. header carries extra
// request headers, which gRPC sends as metadata.
func (w writeCall) over(t *testing.T, surface, base string, client *http.Client, header map[string]string) string {
	t.Helper()
	switch surface {
	case "rest":
		req, _ := http.NewRequestWithContext(t.Context(), w.method, base+w.path, strings.NewReader(w.body))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range header {
			req.Header.Set(k, v)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		buf := make([]byte, 4096)
		n, _ := res.Body.Read(buf)
		if res.StatusCode == http.StatusForbidden {
			return string(buf[:n])
		}
		return ""
	case "grpc":
		cert := client.Transport.(*http.Transport).TLSClientConfig.Clone()
		conn, err := grpc.NewClient(strings.TrimPrefix(base, "https://"), grpc.WithTransportCredentials(credentials.NewTLS(cert)))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		ctx := t.Context()
		for k, v := range header {
			ctx = metadata.AppendToOutgoingContext(ctx, strings.ToLower(k), v)
		}
		desc := &grpc.StreamDesc{ServerStreams: true}
		cs, err := conn.NewStream(ctx, desc, w.grpc)
		if err == nil {
			err = cs.SendMsg(&emptypb.Empty{})
		}
		if err == nil {
			_ = cs.CloseSend()
			err = cs.RecvMsg(&emptypb.Empty{})
		}
		if status.Code(err) == codes.PermissionDenied {
			return status.Convert(err).Message()
		}
		return ""
	default: // mcp
		hc := client
		if len(header) > 0 {
			hc = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
				for k, v := range header {
					r.Header.Set(k, v)
				}
				return client.Transport.RoundTrip(r)
			})}
		}
		cl := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
		s, err := cl.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: base + "/mcp?tools=all", DisableStandaloneSSE: true, HTTPClient: hc}, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		res, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: w.tool, Arguments: map[string]any{}})
		if err != nil {
			return err.Error()
		}
		if res.IsError {
			if txt, ok := res.Content[0].(*mcp.TextContent); ok && strings.Contains(txt.Text, remoteRefusal) {
				return txt.Text
			}
		}
		return ""
	}
}

// serveWrites runs the gateway as `ahto serve` builds it, bound to every address with
// protocol.allow_remote on, sign-in off and testWriteToken (unless the env names another:
// with allow_remote and sign-in off the gateway starts only with one, atlas/adr/0071),
// behind a TLS server for gRPC. A remote caller's socket is peerRemote, otherwise loopback.
func serveWrites(t *testing.T, env map[string]string, remote bool, check func(base string, client *http.Client)) {
	t.Helper()
	serveWritesGateway(t, env, remote, func(_ *protocol.Gateway, base string, client *http.Client) { check(base, client) })
}

// serveWritesGateway is serveWrites that also hands the check the gateway, for its registry.
func serveWritesGateway(t *testing.T, env map[string]string, remote bool, check func(g *protocol.Gateway, base string, client *http.Client)) {
	t.Helper()
	t.Setenv(EnvPrefix+"SETTINGS_FILE", filepath.Join(t.TempDir(), "settings.yaml"))
	t.Setenv(EnvPrefix+"ENV", "development")
	t.Setenv(EnvPrefix+"LOG_LEVEL", "")
	t.Setenv(EnvPrefix+"PROTOCOL_ALLOW_REMOTE", "true")
	for k, v := range map[string]string{"PROTOCOL_LISTEN": "0.0.0.0:8088", "PROTOCOL_WRITE_TOKEN": testWriteToken, "PROTOCOL_TRUSTED_PROXIES": ""} {
		if x, ok := env[k]; ok {
			v = x
		}
		t.Setenv(EnvPrefix+k, v)
	}
	defer func(l zerolog.Logger) { log.Logger = l }(log.Logger)
	runGateway(t, nil, "", func(g *protocol.Gateway) {
		h := g.Router()
		if remote {
			h = remoteOnly(h)
		}
		srv := httptest.NewUnstartedServer(h)
		srv.EnableHTTP2 = true
		srv.StartTLS()
		defer srv.Close()
		tr := srv.Client().Transport.(*http.Transport)
		tr.TLSClientConfig.NextProtos = []string{"h2", "http/1.1"}
		check(g, srv.URL, &http.Client{Transport: tr})
	})
}

var writeSurfaces = []string{"rest", "grpc", "mcp"}

// With sign-in off and protocol.allow_remote on, every class of write in the audit is
// refused over REST, gRPC and MCP for a caller without the write token, with a message that
// names the fix. Forged loopback markers change nothing: the gateway reads the socket, not a
// header a caller sets.
func TestRemoteWritesRefused(t *testing.T) {
	forged := map[string]string{"Ahto-Loopback": "1", "X-Forwarded-For": "127.0.0.1", "Forwarded": "for=127.0.0.1", "Host": "localhost:8088"}
	serveWrites(t, nil, true, func(base string, c *http.Client) {
		for _, w := range remoteWrites {
			for _, s := range writeSurfaces {
				for name, h := range map[string]map[string]string{"plain": nil, "forged": forged} {
					if got := w.over(t, s, base, c, h); !strings.Contains(got, remoteRefusal) || !strings.Contains(got, "sign-in") || !strings.Contains(got, "write_token") {
						t.Errorf("%s over %s (%s): refusal %q does not name the open gateway and the fixes", w.class, s, name, got)
					}
				}
			}
		}
	})
}

var pathVar = regexp.MustCompile(`\{[^}]*\}`)

// Every rpc of the registry that changes something (the gate's own test, protocol.ReadOnly: a
// builtin function call is the one other read, and no name here is a builtin) is refused over
// REST for an anonymous remote caller, so a write rpc added later is covered without a new row.
// The audit table above stays as the per-surface check (gRPC, MCP) of the named classes.
func TestRemoteWritesEveryRpc(t *testing.T) {
	serveWritesGateway(t, nil, true, func(g *protocol.Gateway, base string, c *http.Client) {
		var walked, viaGRPC int
		paths := map[string]bool{}
		for _, rpc := range g.Rpcs() {
			if protocol.ReadOnly(rpc) {
				continue
			}
			w := writeCall{class: rpc.Name, method: http.MethodPost, body: `{}`, tool: rpc.Tool, grpc: rpc.FullMethod()}
			surface := "grpc" // an rpc with no REST route is walked over gRPC instead
			if len(rpc.Bindings) > 0 {
				b := rpc.Bindings[0]
				w.method, w.path, surface = b.Verb, pathVar.ReplaceAllString(b.Template.String(), "x"), "rest"
			} else {
				viaGRPC++
				t.Logf("%s has no REST route: walked over gRPC", rpc.Name)
			}
			if got := w.over(t, surface, base, c, nil); !strings.Contains(got, remoteRefusal) {
				t.Errorf("%s %s (%s) over %s: not refused as a remote write: %q", w.method, w.path, rpc.Name, surface, got)
			}
			walked++
			if surface == "rest" {
				paths[w.method+" "+w.path] = true
			}
		}
		for _, w := range remoteWrites { // the audit table is inside the walk
			if !paths[w.method+" "+w.path] {
				t.Errorf("audit row %q (%s %s) is not in the registry walk", w.class, w.method, w.path)
			}
		}
		t.Logf("walked %d of %d rpcs (the rest are read-only); %d of the walked have no REST route and went over gRPC", walked, len(g.Rpcs()), viaGRPC)
		if walked < 25 {
			t.Errorf("walked only %d write rpcs: the registry or the read-only test changed", walked)
		}
	})
}

// A read is never refused. With allow_remote and sign-in off a write passes the gate (and
// is answered by its backend, not the gate) only with the write token: a caller on this
// machine, a loopback bind, a forwarded request and a trusted proxy peer open nothing
// (atlas/adr/0071).
func TestRemoteWritesAllowed(t *testing.T) {
	probe := remoteWrites[2] // function remove: a name nothing holds answers not found
	withToken := map[string]string{"Ahto-Write": testWriteToken}
	cases := []struct {
		name   string
		env    map[string]string
		remote bool
		header map[string]string
		pass   bool
	}{
		{"remote caller with the write token", nil, true, withToken, true},
		{"caller on this machine with the write token", nil, false, withToken, true},
		{"caller on this machine without the token", nil, false, nil, false},
		{"loopback bind, remote-looking caller", map[string]string{"PROTOCOL_LISTEN": "127.0.0.1:8088"}, true, nil, false},
		{"loopback bind, forwarded from a loopback peer and Host", map[string]string{"PROTOCOL_LISTEN": "127.0.0.1:8088"}, false,
			map[string]string{"X-Forwarded-For": peerRemote, "Host": "localhost:8088"}, false},
		{"loopback bind, forwarded with the token", map[string]string{"PROTOCOL_LISTEN": "127.0.0.1:8088"}, false,
			map[string]string{"X-Forwarded-For": peerRemote, "Ahto-Write": testWriteToken}, true},
		{"trusted proxy peer", map[string]string{"PROTOCOL_TRUSTED_PROXIES": "192.0.2.0/24"}, true, nil, false},
		{"trusted proxy peer by address", map[string]string{"PROTOCOL_TRUSTED_PROXIES": peerRemote}, true, nil, false},
		{"trusted proxy peer with the token", map[string]string{"PROTOCOL_TRUSTED_PROXIES": peerRemote}, true, withToken, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			serveWrites(t, tc.env, tc.remote, func(base string, c *http.Client) {
				for _, s := range writeSurfaces {
					got := probe.over(t, s, base, c, tc.header)
					if tc.pass && got != "" {
						t.Errorf("%s: refused: %s", s, got)
					}
					if !tc.pass && !strings.Contains(got, remoteRefusal) {
						t.Errorf("%s: not refused as a remote write: %q", s, got)
					}
				}
			})
		})
	}
	t.Run("reads are not refused", func(t *testing.T) {
		serveWrites(t, nil, true, func(base string, c *http.Client) {
			req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, base+"/v1/functions", nil)
			res, err := c.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = res.Body.Close()
			if res.StatusCode != http.StatusOK {
				t.Errorf("a remote read answered %d", res.StatusCode)
			}
		})
	})
}

// startWith builds the gateway as `ahto mcp-tools` does (the builder `ahto serve` uses) from
// the config body and returns the error, if any. Sign-in stays off.
func startWith(t *testing.T, body string) error {
	t.Helper()
	for _, k := range []string{"ENV", "CONFIG", "LOG_LEVEL", "LOG_FORMAT", "PUBLIC", "PROTOCOL_WRITE_TOKEN", "PROTOCOL_ALLOW_REMOTE", "PROTOCOL_LISTEN", "PROTOCOL_TRUSTED_PROXIES"} {
		t.Setenv(EnvPrefix+k, "")
	}
	t.Setenv(EnvPrefix+"SETTINGS_FILE", filepath.Join(t.TempDir(), "settings.yaml"))
	defer func(l zerolog.Logger) { log.Logger = l }(log.Logger)
	dir := t.TempDir()
	path := filepath.Join(dir, "ahto.yaml")
	body += "lake:\n  dir: " + filepath.Join(dir, "lake") + "\ntasks:\n  path: " + filepath.Join(dir, "tasks.duckdb") + "\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := New("test")
	cmd.Writer, cmd.ErrWriter = &bytes.Buffer{}, &bytes.Buffer{}
	return cmd.Run(t.Context(), []string{"ahto", "--config", path, "--log-level", "error", "mcp-tools"})
}

// The demo's role (deploy/ansible/roles/ahto) runs a public gateway on a loopback address
// behind its proxy, with allow_remote, sign-in off, no write token and ahto_rpcs_deny. It
// starts because that list denies every write rpc the gateway lists; the same config with
// the deny list taken out, or a write rpc added later and not denied, refuses to start and
// names the fix (atlas/adr/0071).
func TestDemoConfigStarts(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "deploy", "ansible", "roles", "ahto", "defaults", "main.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var role struct {
		ReadOnly bool     `yaml:"ahto_read_only"`
		Deny     []string `yaml:"ahto_rpcs_deny"`
	}
	if err := yaml.Unmarshal(raw, &role); err != nil {
		t.Fatal(err)
	}
	if !role.ReadOnly || len(role.Deny) == 0 {
		t.Fatalf("the demo role is not read-only: %+v", role)
	}
	demo := "public: true\nprotocol:\n  listen: 127.0.0.1:8080\n  allow_remote: true\n"
	deny := "  rpcs:\n    deny:\n"
	for _, d := range role.Deny {
		deny += "      - " + d + "\n"
	}
	if err := startWith(t, demo+deny); err != nil {
		t.Errorf("the demo config does not start: %v", err)
	}
	err = startWith(t, demo)
	if err == nil || !strings.Contains(err.Error(), "protocol.write_token") || !strings.Contains(err.Error(), "refusing to start") {
		t.Errorf("the demo config without its deny list: %v, want a refusal to start", err)
	}
	if err := startWith(t, demo+"  write_token: "+testWriteToken+"\n"); err != nil {
		t.Errorf("the demo config with a write token instead: %v", err)
	}
}

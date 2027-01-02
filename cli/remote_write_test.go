//go:build unix

package cli

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"go.yaml.in/yaml/v4"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/emptypb"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/function/functiontest"
	"github.com/inorbithr/ahto/src/lake/lakedir"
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
// env["PUBLIC"] is AHTO_PUBLIC (off when unset).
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
	lakeDir := env["LAKE"]
	if lakeDir == "" {
		lakeDir = t.TempDir()
	}
	runGatewayOn(t, nil, env["PUBLIC"], lakeDir, func(g *protocol.Gateway) {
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
			if protocol.ReadOnly(rpc) && !protocol.RunsCallerCode(rpc) { // function.Test runs caller code: gated too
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
	// Cases side by side with the same settings and caller share a gateway: a start is nearly
	// all the time of a case, and the probe changes nothing.
	for len(cases) > 0 {
		first, n := cases[0], 1
		for n < len(cases) && cases[n].remote == first.remote && maps.Equal(cases[n].env, first.env) {
			n++
		}
		serveWrites(t, first.env, first.remote, func(base string, c *http.Client) {
			for _, tc := range cases[:n] {
				t.Run(tc.name, func(t *testing.T) {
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
			}
			t.Run("a read is not refused, as: "+first.name, func(t *testing.T) {
				req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, base+"/v1/functions", nil)
				res, err := c.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				_ = res.Body.Close()
				if res.StatusCode != http.StatusOK {
					t.Errorf("a read without the token answered %d", res.StatusCode)
				}
			})
		})
		cases = cases[n:]
	}
}

// installConfig is one install's own defaults, read from its files in deploy/: the env the
// image or unit sets, the ahto.yaml it renders, and whether it is public.
type installConfig struct {
	name, yaml, public string
	env                map[string]string
	wantPublic         bool // the install's config makes the gateway public
	wantMonitorsDenied bool // the config denies the writes of monitors (the role's ahto_rpcs_deny)
}

// roleTemplate is the logic of templates/ahto.yaml.j2, its lines other than comments. The test
// does not run Jinja: it checks the template still holds exactly these lines and applies the
// same steps in Go (roleConfig), so a change to the template fails here until it is mirrored.
var roleTemplate = []string{
	`{% set cfg = ahto_config_base %}`,
	`{% if ahto_read_only %}`,
	`{% set cfg = cfg | combine({'protocol': {'rpcs': {'deny': ahto_rpcs_deny}}}, recursive=True) %}`,
	`{% endif %}`,
	`{% if ahto_monitors %}`,
	`{% set cfg = cfg | combine({'monitors': {'allow_private': ahto_monitors_allow_private, 'items': ahto_monitors}}, recursive=True) %}`,
	`{% endif %}`,
	`{% if ahto_p2p_relay %}`,
	`{% set cfg = cfg | combine({'p2p': ahto_p2p_section}, recursive=True) %}`,
	`{% endif %}`,
	`{% if ahto_tester_link %}`,
	`{% set cfg = cfg | combine({'protocol': {'limits': {'tester_proxy': {'header': ahto_tester_link_header, 'secret_file': ahto_tester_link_secret_file}}}}, recursive=True) %}`,
	`{% endif %}`,
	`{% set cfg = cfg | combine(ahto_config_overrides, recursive=True) %}`,
	`{{ cfg | to_nice_yaml(indent=2, sort_keys=False) }}`,
}

// roleConfig is the ahto.yaml the demo role writes from its defaults: ahto_config_base with
// each "{{ var }}" replaced by that default, then the read-only deny list, then the monitors, then the
// p2p relay (empty by default, so it adds nothing), then the tester link (off by default, so it adds nothing), then ahto_config_overrides, each merged recursively (a list is replaced), as the template says.
func roleConfig(t *testing.T, defaults, template []byte) string {
	t.Helper()
	var lines []string
	inComment := false
	for _, l := range strings.Split(string(template), "\n") {
		l = strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(l, "{#"):
			inComment = !strings.HasSuffix(l, "#}")
			continue
		case inComment:
			inComment = !strings.HasSuffix(l, "#}")
			continue
		case l == "" || strings.HasPrefix(l, "#"):
			continue
		}
		lines = append(lines, l)
	}
	if !slices.Equal(lines, roleTemplate) {
		t.Fatalf("templates/ahto.yaml.j2 changed; mirror it in roleConfig:\n%s", strings.Join(lines, "\n"))
	}
	var vars map[string]any
	if err := yaml.Unmarshal(defaults, &vars); err != nil {
		t.Fatal(err)
	}
	ref := regexp.MustCompile(`^\{\{\s*([a-z_]+)\s*\}\}$`)
	inner := regexp.MustCompile(`\{\{\s*([a-z_]+)\s*\}\}`)
	var expand func(v any) any
	expand = func(v any) any {
		switch x := v.(type) {
		case string:
			if m := ref.FindStringSubmatch(x); m != nil {
				val, ok := vars[m[1]]
				if !ok {
					t.Fatalf("ahto_config_base names %s, which the defaults do not set", m[1])
				}
				return expand(val)
			}
			// A reference inside a string (a monitor's "http://{{ ahto_listen }}/healthz") takes
			// the default's text, as Jinja would print it.
			x = inner.ReplaceAllStringFunc(x, func(r string) string {
				name := inner.FindStringSubmatch(r)[1]
				val, ok := vars[name]
				if !ok {
					t.Fatalf("%q names %s, which the defaults do not set", x, name)
				}
				return fmt.Sprint(val)
			})
			if strings.Contains(x, "{{") {
				t.Fatalf("roleConfig substitutes plain references only: %q", x)
			}
			return x
		case map[string]any:
			for k, e := range x {
				x[k] = expand(e)
			}
		case []any:
			for i, e := range x {
				x[i] = expand(e)
			}
		}
		return v
	}
	var combine func(a, b map[string]any) map[string]any
	combine = func(a, b map[string]any) map[string]any {
		for k, bv := range b {
			am, aok := a[k].(map[string]any)
			bm, bok := bv.(map[string]any)
			if aok && bok {
				a[k] = combine(am, bm)
				continue
			}
			a[k] = bv
		}
		return a
	}
	asMap := func(v any) map[string]any {
		m, _ := v.(map[string]any)
		if m == nil {
			m = map[string]any{}
		}
		return m
	}
	cfg := asMap(expand(vars["ahto_config_base"]))
	if ro, _ := vars["ahto_read_only"].(bool); ro {
		cfg = combine(cfg, map[string]any{"protocol": map[string]any{"rpcs": map[string]any{"deny": vars["ahto_rpcs_deny"]}}})
	}
	if items, _ := vars["ahto_monitors"].([]any); len(items) > 0 {
		cfg = combine(cfg, map[string]any{"monitors": map[string]any{"allow_private": vars["ahto_monitors_allow_private"], "items": expand(items)}})
	}
	if relay := asMap(expand(vars["ahto_p2p_relay"])); len(relay) > 0 {
		network := combine(asMap(relay["network"]), asMap(expand(vars["ahto_p2p_network"])))
		p2p := map[string]any{}
		for k, v := range relay {
			if k != "network" {
				p2p[k] = v
			}
		}
		p2p["networks"] = []any{network}
		cfg = combine(cfg, map[string]any{"p2p": p2p})
	}
	if on, _ := vars["ahto_tester_link"].(bool); on {
		cfg = combine(cfg, map[string]any{"protocol": map[string]any{"limits": map[string]any{"tester_proxy": map[string]any{
			"header": vars["ahto_tester_link_header"], "secret_file": vars["ahto_tester_link_secret_file"]}}}})
	}
	cfg = combine(cfg, asMap(expand(vars["ahto_config_overrides"])))
	// The webhook's secret file is placed on the server by its owner, never by the role: a
	// stand-in takes its path here, so the config loads as it does there.
	if wh := asMap(asMap(cfg["lake"])["webhook"]); wh["secret_file"] != nil {
		f := filepath.Join(t.TempDir(), "webhook.secret")
		if err := os.WriteFile(f, []byte("test-only-webhook-secret-0123456789"), 0o600); err != nil {
			t.Fatal(err)
		}
		wh["secret_file"] = f
	}
	out, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// installConfigs reads the defaults of the demo role, the container image and the Helm chart.
func installConfigs(t *testing.T) []installConfig {
	t.Helper()
	read := func(path ...string) []byte {
		b, err := os.ReadFile(filepath.Join(append([]string{".."}, path...)...))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	demo := roleConfig(t, read("deploy", "ansible", "roles", "ahto", "defaults", "main.yml"), read("deploy", "ansible", "roles", "ahto", "templates", "ahto.yaml.j2"))
	// The image's ENV lines, and the listen address its CMD gives.
	image := map[string]string{"PROTOCOL_LISTEN": "0.0.0.0:8080"}
	for _, line := range strings.Split(string(read("deploy", "docker", "Dockerfile")), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue // the comments name variables an operator may set
		}
		for _, m := range regexp.MustCompile(`\bAHTO_([A-Z_]+)=(\S+)`).FindAllStringSubmatch(line, -1) {
			image[m[1]] = m[2]
		}
	}
	if image["PROTOCOL_ALLOW_REMOTE"] != "true" {
		t.Fatalf("the image no longer sets allow_remote: %v", image)
	}
	// The chart renders values.config to the mounted ahto.yaml and runs the image.
	var values struct {
		Config map[string]any `yaml:"config"`
	}
	if err := yaml.Unmarshal(read("deploy", "helm", "ahto", "values.yaml"), &values); err != nil {
		t.Fatal(err)
	}
	chart, err := yaml.Marshal(values.Config)
	if err != nil {
		t.Fatal(err)
	}
	return []installConfig{
		{name: "demo role", yaml: demo, wantPublic: true, wantMonitorsDenied: true},
		{name: "container image", env: image},
		{name: "helm chart", yaml: string(chart), env: image},
	}
}

// An upgrade never leaves an install refusing to start: the demo role, the container image
// and the Helm chart, each with its own defaults (allow_remote, sign-in off, no write token
// set), start with a write token minted and kept under the data dir, the one `ahto
// write-token` prints. A write from another machine without it is refused with remote_write,
// one with it passes the gate, and a read needs none (atlas/adr/0071).
func TestInstallDefaultsStartClosed(t *testing.T) {
	for _, ic := range installConfigs(t) {
		t.Run(ic.name, func(t *testing.T) {
			t.Setenv("AHTO_WRITE_TOKEN", "")
			t.Setenv("XDG_DATA_HOME", t.TempDir())
			t.Setenv(EnvPrefix+"SETTINGS_FILE", filepath.Join(t.TempDir(), "settings.yaml"))
			for _, k := range []string{"ENV", "LOG_LEVEL", "PROTOCOL_WRITE_TOKEN", "PROTOCOL_TRUSTED_PROXIES", "PROTOCOL_ALLOW_REMOTE", "PROTOCOL_LISTEN", "PROTOCOL_ADMIN_LISTEN"} {
				t.Setenv(EnvPrefix+k, "")
			}
			t.Setenv(EnvPrefix+"CONFIG", "")
			if ic.yaml != "" {
				path := filepath.Join(t.TempDir(), "ahto.yaml")
				if err := os.WriteFile(path, []byte(ic.yaml), 0o600); err != nil {
					t.Fatal(err)
				}
				t.Setenv(EnvPrefix+"CONFIG", path)
			}
			for k, v := range ic.env {
				t.Setenv(EnvPrefix+k, v)
			}
			defer func(l zerolog.Logger) { log.Logger = l }(log.Logger)
			runGateway(t, nil, ic.public, func(g *protocol.Gateway) {
				tok := g.WriteToken()
				if tok == "" || tok != lakedir.ReadWriteToken(lakedir.Default()) {
					t.Fatalf("token %q, kept %q", tok, lakedir.ReadWriteToken(lakedir.Default()))
				}
				h := remoteOnly(g.Router())
				call := func(method, path string, header ...string) *httptest.ResponseRecorder {
					req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(`{}`))
					req.Header.Set("Content-Type", "application/json")
					for i := 0; i+1 < len(header); i += 2 {
						req.Header.Set(header[i], header[i+1])
					}
					rec := httptest.NewRecorder()
					h.ServeHTTP(rec, req)
					return rec
				}
				// task add: a write every install lists, refused in public mode by its service.
				if rec := call(http.MethodPost, "/v1/tasks"); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), protocol.ReasonRemoteWrite) {
					t.Errorf("a write without the token: %d %s", rec.Code, rec.Body)
				}
				if rec := call(http.MethodPost, "/v1/tasks", protocol.WriteHeader, tok); strings.Contains(rec.Body.String(), protocol.ReasonRemoteWrite) {
					t.Errorf("a write with the token was refused by the gate: %d %s", rec.Code, rec.Body)
				}
				// The role denies the monitor writes: the rpcs do not exist, token or not (405: the
				// path only takes the read), so a change to the rpc names that stops the deny matching fails here. The read stays.
				if ic.wantMonitorsDenied {
					for _, c := range [][2]string{{http.MethodPost, "/v1/monitors"}, {http.MethodDelete, "/v1/monitors/x"}, {http.MethodPatch, "/v1/monitors/x"}, {http.MethodPost, "/v1/monitors/x/last-failure"}} {
						for _, hdr := range [][]string{nil, {protocol.WriteHeader, tok}} {
							if rec := call(c[0], c[1], hdr...); rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
								t.Errorf("%s %s (header %v) on the demo: %d %s, want 404 or 405", c[0], c[1], hdr != nil, rec.Code, rec.Body)
							}
						}
					}
					if rec := call(http.MethodGet, "/v1/monitors"); rec.Code != http.StatusOK {
						t.Errorf("the monitor list on the demo: %d %s", rec.Code, rec.Body)
					}
				}
				if rec := call(http.MethodGet, "/v1/functions"); rec.Code != http.StatusOK {
					t.Errorf("a read: %d %s", rec.Code, rec.Body)
				}
				if rec := call(http.MethodGet, "/v1/base/info"); !strings.Contains(rec.Body.String(), `"public":true`) == ic.wantPublic {
					t.Errorf("public want %v: %s", ic.wantPublic, rec.Body)
				}
			})
		})
	}
}

// functionTestBody is a FunctionService.Test request over REST: the todo_count example,
// uploaded with its manifest, over no rows. It changes nothing and runs caller-supplied wasm.
// lakeDir gets the compiled module first, in the folder a gateway keeps them in: compiling a
// Go module of 2 to 3 MB with the race detector on a busy host took longer than the 30 s one
// call may take (#1668), and how long a compile takes is not what the test is about.
func functionTestBody(t *testing.T, lakeDir string) string {
	t.Helper()
	const example = "../examples/functions/todo_count"
	m, err := os.ReadFile(filepath.Join(example, function.ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	module := functiontest.Module(t, example)
	manifest, err := function.ParseManifest(m)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := function.New(function.Options{CompileDir: compileDir})
	if err != nil {
		t.Fatal(err)
	}
	fn, err := rt.Compile(t.Context(), manifest, module)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(fn.Close(t.Context()), rt.Close(t.Context())); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(lakeDir, lakedir.Cache, "wasm"), os.DirFS(compileDir)); err != nil {
		t.Fatal(err)
	}
	b, err := protojson.Marshal(&functionv1.TestRequest{
		Source: &functionv1.TestRequest_Upload{Upload: &functionv1.Upload{Manifest: m, Module: module}},
		Rows:   &functionv1.Batch{Columns: []*functionv1.Column{{Name: "blob_oid", Type: functionv1.ColumnType_COLUMN_TYPE_VARCHAR}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// function.Test is read-only but runs the wasm the caller sends (protocol.RunsCallerCode),
// so with allow_remote on and sign-in off it needs the write token like a write: an
// untokened remote caller is refused with remote_write, one with the token runs it. A public
// gateway still refuses it, with the token too (the function service's public refusal).
func TestRemoteFunctionTestNeedsToken(t *testing.T) {
	lakeDir := t.TempDir()
	body := functionTestBody(t, lakeDir)
	call := func(t *testing.T, base string, c *http.Client, token string) (int, string) {
		t.Helper()
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, base+"/v1/functions:test", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Ahto-Write", token)
		}
		res, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		out, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(out)
	}
	t.Run("not public", func(t *testing.T) {
		serveWrites(t, map[string]string{"LAKE": lakeDir}, true, func(base string, c *http.Client) {
			if code, out := call(t, base, c, ""); code != http.StatusForbidden || !strings.Contains(out, protocol.ReasonRemoteWrite) {
				t.Errorf("untokened remote function.Test answered %d %s, want 403 %s", code, out, protocol.ReasonRemoteWrite)
			}
			start := time.Now()
			if code, out := call(t, base, c, testWriteToken); code != http.StatusOK || !strings.Contains(out, `"status":"ok"`) {
				t.Errorf("function.Test with the write token answered %d %s, want 200 and a run with status ok", code, out)
			}
			t.Logf("the call that runs the module took %s", time.Since(start).Round(time.Millisecond))
		})
	})
	t.Run("public", func(t *testing.T) {
		serveWrites(t, map[string]string{"PUBLIC": "true"}, true, func(base string, c *http.Client) {
			for _, tok := range []string{"", testWriteToken} {
				if code, out := call(t, base, c, tok); code != http.StatusForbidden {
					t.Errorf("public function.Test (token %q) answered %d %s, want 403", tok, code, out)
				}
			}
		})
	})
}

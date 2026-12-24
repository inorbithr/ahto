package cli

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/inorbithr/ahto/src/adapters"
	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/sandbox"
)

// fill gives every setting under v a value: every string names its own key, every
// pointer points at something and every map and list has one entry.
func fill(v reflect.Value, key string, depth int) {
	if depth > 12 {
		return
	}
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
		}
		fill(v.Elem(), key, depth+1)
	case reflect.Struct:
		for f, fv := range v.Fields() {
			if f.IsExported() {
				fill(fv, key+"."+f.Name, depth+1)
			}
		}
	case reflect.Map:
		m, e := reflect.MakeMap(v.Type()), reflect.New(v.Type().Elem()).Elem()
		fill(e, key+".*", depth+1)
		k := reflect.New(v.Type().Key()).Elem()
		if k.Kind() == reflect.String {
			k.SetString("x")
		}
		m.SetMapIndex(k, e)
		v.Set(m)
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fill(v.Index(0), key+".*", depth+1)
	case reflect.String:
		v.SetString("/filled" + key)
	}
}

// Every path setting is one of these, protected from sandboxed programs, or in
// openPaths. A new one fails here until it is put in the right list.
func TestSandboxProtectedSettings(t *testing.T) {
	var cfg Settings
	cfg.SetDefaults(config.Test)
	fill(reflect.ValueOf(&cfg).Elem(), "", 0)
	for _, kind := range adapters.Kinds() {
		var one adapters.Settings
		if err := yaml.Load([]byte("x: {kind: "+kind+"}"), &one); err != nil {
			t.Fatal(err)
		}
		e, _ := one.Entry("x")
		fill(reflect.ValueOf(e.Options), "."+kind, 0)
		if err := cfg.Adapters.Set(kind, kind, e.Options); err != nil {
			t.Fatal(err)
		}
	}
	var keys []string
	pathSettings(reflect.ValueOf(&cfg), "", "", func(key, _ string) { keys = append(keys, key) })
	slices.Sort(keys)
	keys = slices.Compact(keys)
	t.Log(keys)
	want := append([]string{}, protectedSettings...)
	want = append(want, openPaths...)
	slices.Sort(want)
	if !slices.Equal(keys, want) {
		for _, k := range keys {
			if !slices.Contains(want, k) {
				t.Errorf("not listed: %s", k)
			}
		}
		for _, k := range want {
			if !slices.Contains(keys, k) {
				t.Errorf("listed, but no such setting: %s", k)
			}
		}
	}

	t.Setenv("AHTO_CAS_DIR", "/env/cas")
	t.Setenv("AHTO_PUBLISH_KEY_FILE", "/env/key")
	t.Setenv("AHTO_SETTINGS_FILE", "/env/settings.yaml")
	cfg.P2P.Dir, cfg.P2P.Networks[0].KeyFile = "/node", "keys/n.key"
	t.Setenv("AHTO_PROTOCOL_TLS_CERT_FILE", "/env/node.crt")
	got, public := protectedPaths(cfg, config.Test)
	for _, p := range []string{"/env/cas", "/env/key", "/env/settings.yaml", "/node", "/node/keys/n.key", "/filled.Lake.Dir", "/filled.Tasks.Path", "/filled.Runs.Path"} {
		if !slices.Contains(got, filepath.FromSlash(p)) {
			t.Errorf("not protected: %s in %v", p, got)
		}
	}
	for _, p := range []string{"/env/node.crt", "/filled.Protocol.TLS.CertFile"} {
		if !slices.Contains(public, filepath.FromSlash(p)) || slices.Contains(got, filepath.FromSlash(p)) {
			t.Errorf("not a certificate to read only: %s in %v", p, public)
		}
	}
}

var protectedSettings = []string{
	"adapters.*.attach.*.path",
	"adapters.*.dir",
	"adapters.*.password.file",
	"adapters.*.path",
	"adapters.*.secrets.*.secret_params.*.file",
	"adapters.*.temp_directory",
	"agents.dispatch.firecracker.base_dir",
	"agents.dispatch.peers.*.ca_file",
	"debug.ingest.token_file",
	"debug.path",
	"history.path",
	"identity.owner_key_file",
	"identity.sso.github.client_secret_file",
	"identity.sso.google.client_secret_file",
	"lake.dir",
	"lake.git.credentials.*.password.file",
	"lake.locations.*.dir",
	"lake.webhook.secret_file",
	"mail.smtp.password.file",
	"monitors.dir",
	"p2p.dir",
	"p2p.networks.*.audit.dir",
	"p2p.networks.*.authority.dir",
	"p2p.networks.*.key_file",
	"p2p.networks.*.psk_file",
	"p2p.phone.push.key_file",
	"protocol.limits.idempotency.path",
	"protocol.limits.tester_proxy.secret_file",
	"protocol.tls.cert_file",
	"protocol.tls.key_file",
	"runs.path",
	"tasks.issues.token.file",
	"tasks.path",
}

// standIn is a provider that confines nothing: it puts its own word before the argv.
type standIn struct{ sandbox.Provider }

func (standIn) Name() string { return "seatbelt" }
func (standIn) Confinement() sandbox.Confinement {
	return sandbox.Confinement{FS: "seatbelt", Net: "gate", Proc: "seatbelt"}
}
func (standIn) Command(p sandbox.Policy, argv []string) ([]string, []string, error) {
	return append([]string{"confine"}, argv...), []string{"WRITE=" + strings.Join(p.Write, ":"), "HOSTS=" + strings.Join(p.Egress, ",")}, nil
}

// A certificate may lie in a folder a program reads, and not in one it writes. A key file
// beside it, or the same file named as the key, may be in neither.
func TestSandboxCertificates(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", filepath.Join(base, "home"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(base, "data"))
	work, certs := filepath.Join(base, "work"), filepath.Join(base, "certs")
	for _, dir := range []string{work, certs} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	old := sandboxConfiner
	t.Cleanup(func() { sandboxConfiner = old })
	sandboxConfiner = func(agent.OSSandbox) (sandbox.Confiner, error) { return standIn{}, nil }
	readable, writable := filepath.Join(certs, "a.pem"), filepath.Join(work, "a.pem")
	// Links that lie where no program comes: to each, and by way of a link the program can change.
	links := filepath.Join(base, "links")
	toRead, toWrite, byWrite := filepath.Join(links, "read.pem"), filepath.Join(links, "write.pem"), filepath.Join(links, "way", "a.pem")
	if err := errors.Join(os.Mkdir(links, 0o700), os.WriteFile(readable, nil, 0o600), os.WriteFile(writable, nil, 0o600),
		os.Symlink(readable, toRead), os.Symlink("../work/a.pem", toWrite),
		os.Symlink(certs, filepath.Join(work, "certs")), os.Symlink(filepath.Join(work, "certs"), filepath.Join(links, "way"))); err != nil {
		t.Skip(err)
	}
	for name, c := range map[string]struct {
		change  func(*Settings)
		refused bool
	}{
		"control":             {func(*Settings) {}, false},
		"node, read":          {func(c *Settings) { c.Protocol.TLS.CertFile = readable }, false},
		"node, written":       {func(c *Settings) { c.Protocol.TLS.CertFile = writable }, true},
		"peer, read":          {func(c *Settings) { c.Agents.Dispatch.Peers = map[string]agent.DispatchPeer{"p": {CAFile: readable}} }, false},
		"peer, written":       {func(c *Settings) { c.Agents.Dispatch.Peers = map[string]agent.DispatchPeer{"p": {CAFile: writable}} }, true},
		"a link, read":        {func(c *Settings) { c.Protocol.TLS.CertFile = toRead }, false},
		"a link, written":     {func(c *Settings) { c.Protocol.TLS.CertFile = toWrite }, true},
		"by a link, written":  {func(c *Settings) { c.Protocol.TLS.CertFile = byWrite }, true},
		"key by a link, read": {func(c *Settings) { c.Protocol.TLS.KeyFile = toRead }, true},
		"key by a link":       {func(c *Settings) { c.Protocol.TLS.KeyFile = toWrite }, true},
		"key":                 {func(c *Settings) { c.Protocol.TLS.KeyFile = readable }, true},
		"certificate and key": {func(c *Settings) { c.Protocol.TLS.CertFile, c.Protocol.TLS.KeyFile = readable, readable }, true},
	} {
		t.Run(name, func(t *testing.T) {
			var cfg Settings
			cfg.SetDefaults(config.Test)
			cfg.Agents.OSSandbox.Read = []string{certs}
			c.change(&cfg)
			if _, err := sandboxStart(cfg, work, "", []string{"x"}); (err != nil) != c.refused {
				t.Errorf("refused %v, want %v: %v", err != nil, c.refused, err)
			}
		})
	}
}

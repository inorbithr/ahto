package cli

import (
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/inorbithr/ahto/src/adapters"
	"github.com/inorbithr/ahto/src/config"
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
	got := protectedPaths(cfg, config.Test)
	for _, p := range []string{"/env/cas", "/env/key", "/env/settings.yaml", "/node", "/node/keys/n.key", "/filled.Lake.Dir", "/filled.Tasks.Path", "/filled.Runs.Path"} {
		if !slices.Contains(got, filepath.FromSlash(p)) {
			t.Errorf("not protected: %s in %v", p, got)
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
	"identity.owner_key_file",
	"identity.sso.github.client_secret_file",
	"identity.sso.google.client_secret_file",
	"lake.dir",
	"lake.git.credentials.*.password.file",
	"lake.locations.*.dir",
	"lake.webhook.secret_file",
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

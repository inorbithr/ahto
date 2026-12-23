package config

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v4"
)

func lookup(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func TestEnvironments(t *testing.T) {
	for in, want := range map[string]Environment{"dev": Development, " PROD ": Production, "staging": Staging, "test": Test} {
		if got, err := ParseEnvironment(in); err != nil || got != want {
			t.Errorf("ParseEnvironment(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := ParseEnvironment("moon"); err == nil {
		t.Error("unknown environment accepted")
	}
	if env, err := EnvironmentFrom("AHTO_", lookup(nil)); err != nil || env != Development {
		t.Errorf("unset = %q, %v", env, err)
	}
	if env, err := EnvironmentFrom("AHTO_", lookup(map[string]string{"AHTO_ENV": "prod"})); err != nil || !env.IsProduction() {
		t.Errorf("AHTO_ENV=prod = %q, %v", env, err)
	}
	for _, env := range Environments() {
		if err := Default(env).Validate(); err != nil {
			t.Errorf("Default(%s): %v", env, err)
		}
	}
}

func writeFiles(t *testing.T, dir string, files map[string]string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestLoadLayers(t *testing.T) {
	ctx := context.Background()
	dir := writeFiles(t, t.TempDir(), map[string]string{
		"staging.yaml": "# staging\nlog:\n  level: warn\n",
		"empty.yaml":   "# nothing set\n",
		"old.json":     `{"log": {"level": "error"}}`,
	})
	env := Env("AHTO_", lookup(map[string]string{"AHTO_LOG_FORMAT": "console", "AHTO_ENV": "production"}))

	cfg, err := Load[Config](ctx, Staging, File(filepath.Join(dir, "staging.yaml")), File(filepath.Join(dir, "empty.yaml")), env)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Config{Env: Staging, Log: Log{Level: "warn", Format: "console"}}); cfg != want {
		t.Errorf("got %+v, want %+v", cfg, want)
	}

	// A later source wins; JSON is read by the same parser.
	cfg, err = Load[Config](ctx, Staging, Path(filepath.Join(dir, "old.json")), Values("flags", map[string]any{"log.level": "info"}))
	if err != nil || cfg.Log.Level != "info" {
		t.Errorf("override: %+v, %v", cfg, err)
	}
	cfg, err = Load[Config](ctx, Staging, Path(filepath.Join(dir, "old.json")))
	if err != nil || cfg.Log.Level != "error" {
		t.Errorf("json: %+v, %v", cfg, err)
	}

	if got, ok := FromContext[Config](WithContext(ctx, cfg)); !ok || got != cfg {
		t.Errorf("context round trip: %+v, %v", got, ok)
	}
}

// serviceA is how a service extends the base: embed Config inline, add
// sections, and chain SetDefaults and Validate.
type serviceA struct {
	Config `yaml:",inline"`
	HTTP   serviceHTTP `yaml:"http"`
	Peers  []string    `yaml:"peers"`
}

type serviceHTTP struct {
	Addr        string        `yaml:"addr"`
	ReadTimeout time.Duration `yaml:"read_timeout"`
	MaxConns    int           `yaml:"max_conns"`
	TLS         bool          `yaml:"tls"`
}

func (c *serviceA) SetDefaults(env Environment) {
	c.Config.SetDefaults(env)
	c.HTTP = serviceHTTP{Addr: "127.0.0.1:8080", ReadTimeout: 5 * time.Second, MaxConns: 100}
	if env.IsProduction() {
		c.HTTP.TLS = true
	}
}

func (c serviceA) Validate() error {
	var err error
	if c.HTTP.MaxConns < 1 {
		err = fmt.Errorf("http.max_conns: %d is below 1", c.HTTP.MaxConns)
	}
	return errors.Join(c.Config.Validate(), err)
}

func TestServiceExtendsBase(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	shared := writeFiles(t, filepath.Join(root, "configs"), map[string]string{
		"base.yaml":       "log:\n  format: json\n",
		"production.yaml": "env: production\nlog:\n  level: warn\n",
		"local.yaml":      "log:\n  level: trace\n",
	})
	own := writeFiles(t, filepath.Join(root, "services", "a"), map[string]string{
		"base.yaml":       "http:\n  addr: 0.0.0.0:9000\npeers: [a, b]\n",
		"production.yaml": "log:\n  level: error\nhttp:\n  max_conns: 5000\npeers: [c]\n",
	})
	vars := Env("AHTO_", lookup(map[string]string{"AHTO_HTTP_READ_TIMEOUT": "30s", "AHTO_HTTP_MAX_CONNS": "7000", "AHTO_HTTP_TLS": "false"}))

	// Production: shared base, shared production, shared local, service base,
	// service production, variables. Each later layer wins key by key.
	got, err := Load[serviceA](ctx, Production, Dir(shared), Dir(own), vars)
	if err != nil {
		t.Fatal(err)
	}
	want := serviceA{
		Config: Config{Env: Production, Log: Log{Level: "error", Format: "json"}},
		HTTP:   serviceHTTP{Addr: "0.0.0.0:9000", ReadTimeout: 30 * time.Second, MaxConns: 7000, TLS: false},
		Peers:  []string{"c"},
	}
	if fmt.Sprintf("%+v", got) != fmt.Sprintf("%+v", want) {
		t.Errorf("production:\n got %+v\nwant %+v", got, want)
	}

	// Test: no production file, no local file; the service's defaults hold.
	got, err = Load[serviceA](ctx, Test, Dir(shared), Dir(own))
	if err != nil {
		t.Fatal(err)
	}
	if got.Log != (Log{Level: "warn", Format: "json"}) || got.HTTP.MaxConns != 100 || got.HTTP.Addr != "0.0.0.0:9000" || len(got.Peers) != 2 {
		t.Errorf("test: %+v", got)
	}

	// The base rules and the service rules both run; the base is reachable.
	_, err = Load[serviceA](ctx, Test, Values("bad", map[string]any{"http.max_conns": 0, "log.level": "loud"}))
	if err == nil || !strings.Contains(err.Error(), "http.max_conns") || !strings.Contains(err.Error(), "log.level") {
		t.Errorf("validate: %v", err)
	}
	if got.Base().Log != got.Log {
		t.Error("Base does not return the embedded settings")
	}
}

func TestLoadRefuses(t *testing.T) {
	ctx := context.Background()
	write := func(body string) Source {
		return File(filepath.Join(writeFiles(t, t.TempDir(), map[string]string{"c.yaml": body}), "c.yaml"))
	}
	for name, tc := range map[string]struct {
		src  Source
		want string
	}{
		"missing file":      {File(filepath.Join(t.TempDir(), "none.yaml")), "no such file"},
		"missing directory": {Dir(filepath.Join(t.TempDir(), "none")), "no such file"},
		"unknown key":       {write("logg: {}\n"), "logg"},
		"service key":       {write("http:\n  addr: x\n"), "http"},
		"other environment": {write("env: production\n"), `is for environment "production"`},
		"short environment": {write("env: dev\n"), `is for environment "dev"`},
		"not a mapping":     {write("- a\n- b\n"), "c.yaml"},
		"bad level":         {write("log:\n  level: loud\n"), "log.level"},
		"bad format":        {Env("X_", lookup(map[string]string{"X_LOG_FORMAT": "xml"})), "log.format"},
	} {
		if _, err := Load[Config](ctx, Development, tc.src); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to contain %q", name, err, tc.want)
		}
	}
	if _, err := Load[serviceA](ctx, Development, Env("X_", lookup(map[string]string{"X_HTTP_MAX_CONNS": "many"}))); err == nil {
		t.Error("text accepted for a number")
	}
}

// A directory that gives no settings is refused by its path, and one file is enough.
func TestDirWithoutSettings(t *testing.T) {
	ctx := context.Background()
	for name, files := range map[string]map[string]string{
		"empty":             {},
		"another name":      {"ahto.yaml": "log:\n  level: warn\n"},
		"other environment": {"production.yaml": "log:\n  level: warn\n"},
	} {
		dir := t.TempDir()
		writeFiles(t, dir, files)
		if _, err := Load[Config](ctx, Development, Path(dir)); err == nil || !strings.Contains(err.Error(), dir) || !strings.Contains(err.Error(), "development.yaml") {
			t.Errorf("%s: err = %v, want it to name %s and the files it looked for", name, err, dir)
		}
	}
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"local.yaml": "log:\n  level: warn\n"})
	if cfg, err := Load[Config](ctx, Development, Path(dir)); err != nil || cfg.Log.Level != "warn" {
		t.Errorf("local.yaml alone: %q, %v", cfg.Log.Level, err)
	}
}

// A list setting comes from its variable, as YAML text or with commas, and replaces the file's list.
func TestEnvList(t *testing.T) {
	ctx := context.Background()
	file := File(filepath.Join(writeFiles(t, t.TempDir(), map[string]string{"c.yaml": "peers: [old]\n"}), "c.yaml"))
	load := func(v string) (serviceA, error) {
		return Load[serviceA](ctx, Development, file, Env("X_", lookup(map[string]string{"X_PEERS": v})))
	}
	for v, want := range map[string][]string{
		"":                       {"old"},
		"github.com/acme/*":      {"github.com/acme/*"},
		" a.b/c-* , d.e/f/** ,7": {"a.b/c-*", "d.e/f/**", "7"},
		"*, true, #x":            {"*", "true", "#x"},
		"a.b/[cd]-*, 007":        {"a.b/[cd]-*", "007"},
		"[a.b/c-*, 'd, e', 007]": {"a.b/c-*", "d, e", "007"},
		" [] ":                   nil,
	} {
		if got, err := load(v); err != nil || !slices.Equal(got.Peers, want) {
			t.Errorf("%q: peers = %q, %v, want %q", v, got.Peers, err, want)
		}
	}
	for _, v := range []string{",", "a,,b", "a,", "[a, b", "[*, a]", "[a] b", "[{a: b}]", `"a"`, "'a,b'", "a\nb"} {
		if got, err := load(v); err == nil || !strings.Contains(err.Error(), "X_PEERS") {
			t.Errorf("%q: peers = %q, err = %v, want a refusal that names X_PEERS", v, got.Peers, err)
		}
	}
}

// words reads itself from text split at spaces or commas, as protocol.AddressList does.
type words []string

func (w *words) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		*w = strings.FieldsFunc(n.Value, func(r rune) bool { return r == ',' || r == ' ' })
		return nil
	}
	return n.Decode((*[]string)(w))
}

// A list type that decodes itself gets the text of its variable unchanged, and a YAML list as one.
func TestEnvOwnDecoder(t *testing.T) {
	type cfg struct {
		Peers words `yaml:"peers"`
	}
	for v, want := range map[string]words{
		"a": {"a"}, "a,b": {"a", "b"}, "a b": {"a", "b"}, " a, b , ": {"a", "b"}, ",": {}, "[a, b]": {"a", "b"},
	} {
		got, err := Load[cfg](context.Background(), Development, Env("X_", lookup(map[string]string{"X_PEERS": v})))
		if err != nil || !slices.Equal(got.Peers, want) {
			t.Errorf("%q: peers = %q, %v, want %q", v, got.Peers, err, want)
		}
	}
}

// Trace says which layer set each key; Edit and Optional make the saved file.
func TestTraceEditOptional(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	saved := filepath.Join(dir, "settings.yaml")
	files := writeFiles(t, dir, map[string]string{"base.yaml": "http:\n  addr: 0.0.0.0:9000\npeers: [a, b]\n"})
	env := Env("AHTO_", lookup(map[string]string{"AHTO_HTTP_MAX_CONNS": "7"}))

	// No saved file yet: Optional adds nothing.
	_, traced, err := Trace[serviceA](ctx, Development, File(filepath.Join(files, "base.yaml")), Optional(saved), env)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Traced{}
	for _, tr := range traced {
		got[tr.Key()] = tr
	}
	for key, want := range map[string][3]string{ // value, default, layer
		"http.addr":         {"0.0.0.0:9000", "127.0.0.1:8080", filepath.Join(files, "base.yaml")},
		"http.max_conns":    {"7", "100", "environment AHTO_*"},
		"http.read_timeout": {"5s", "5s", ""},
		"peers":             {"[a, b]", "[]", filepath.Join(files, "base.yaml")},
	} {
		tr := got[key]
		if g := [3]string{Text(tr.Value), Text(tr.Default), tr.Layer}; g != want {
			t.Errorf("%s = %q, want %q", key, g, want)
		}
	}
	if k := got["peers"].Kind(); k != List || !got["peers"].Plain() {
		t.Errorf("peers kind %s plain %v", k, got["peers"].Plain())
	}

	// Edit writes keys into the saved file and takes them out again.
	data, err := Edit(nil, map[string]any{"http.addr": "127.0.0.1:7000", "http.tls": true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(saved, data, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, traced, err := Trace[serviceA](ctx, Development, File(filepath.Join(files, "base.yaml")), Optional(saved), env)
	if err != nil || cfg.HTTP.Addr != "127.0.0.1:7000" || !cfg.HTTP.TLS {
		t.Fatalf("saved: %+v, %v", cfg.HTTP, err)
	}
	for _, tr := range traced {
		if tr.Key() == "http.addr" && tr.Layer != saved {
			t.Errorf("http.addr layer %q", tr.Layer)
		}
	}
	data, err = Edit(data, nil, []string{"http.addr", "http.tls"})
	if err != nil || data != nil {
		t.Errorf("reset all = %q, %v", data, err)
	}

	// A saved file with only blank lines or comments holds no document: Trace reads it as
	// empty and Edit writes into it.
	for _, blank := range []string{"\n  \n", "# nothing yet\n"} {
		if err := os.WriteFile(saved, []byte(blank), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := Trace[serviceA](ctx, Development, Optional(saved)); err != nil {
			t.Errorf("trace over %q: %v", blank, err)
		}
		if data, err := Edit([]byte(blank), map[string]any{"http.tls": true}, nil); err != nil || !strings.Contains(string(data), "tls: true") {
			t.Errorf("edit over %q: %q, %v", blank, data, err)
		}
	}

	// A bad value in candidate text is refused before it is saved.
	if _, _, err := Trace[serviceA](ctx, Development, TextSource("saved", []byte("http:\n  max_conns: 0\n"))); err == nil {
		t.Error("max_conns 0 accepted")
	}
}

// A map and a list of maps come from their variable as YAML text only.
func TestEnvMap(t *testing.T) {
	type item struct {
		Name string `yaml:"name"`
	}
	type settings struct {
		Config `yaml:",inline"`
		Labels map[string]string `yaml:"labels"`
		Items  []item            `yaml:"items"`
	}
	load := func(name, v string) (settings, error) {
		return Load[settings](context.Background(), Development, Env("X_", lookup(map[string]string{name: v})))
	}
	if got, err := load("X_LABELS", "{a: b, c: 007}"); err != nil || got.Labels["a"] != "b" || got.Labels["c"] != "007" {
		t.Errorf("labels = %v, %v", got.Labels, err)
	}
	if got, err := load("X_ITEMS", "[{name: a}, {name: b}]"); err != nil || !slices.Equal(got.Items, []item{{"a"}, {"b"}}) {
		t.Errorf("items = %v, %v", got.Items, err)
	}
	for name, v := range map[string]string{"X_LABELS": "a=b", "X_ITEMS": "a, b"} {
		if _, err := load(name, v); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s=%s: err = %v, want a refusal that names it", name, v, err)
		}
	}
}

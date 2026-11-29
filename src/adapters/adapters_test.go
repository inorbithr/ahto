package adapters_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/inorbithr/ahto/src/adapters"
	"github.com/inorbithr/ahto/src/config"
)

// fake is a kind a service could add itself; it proves the registry is open.
type fakeSettings struct {
	URL      string          `yaml:"url"`
	Retries  int             `yaml:"retries"`
	Password adapters.Secret `yaml:"password"`
}

func (s *fakeSettings) SetDefaults() { s.URL, s.Retries = "mem://default", 3 }

func (s fakeSettings) Validate() error {
	if s.URL == "" {
		return errors.New("url is empty")
	}
	return s.Password.Validate()
}

type fake struct {
	settings fakeSettings
	closed   *[]string
}

func (*fake) Kind() string               { return "fake" }
func (*fake) Ping(context.Context) error { return nil }
func (f *fake) Close() error {
	*f.closed = append(*f.closed, f.settings.URL)
	return nil
}

var closed []string

func init() {
	adapters.Register("fake", func(_ context.Context, s fakeSettings) (*fake, error) {
		if s.URL == "mem://broken" {
			return nil, errors.New("cannot reach it")
		}
		return &fake{settings: s, closed: &closed}, nil
	})
}

type settings struct {
	config.Config `yaml:",inline"`
	Adapters      adapters.Settings `yaml:"adapters"`
}

func (s *settings) SetDefaults(env config.Environment) { s.Config.SetDefaults(env) }
func (s settings) Validate() error {
	return errors.Join(s.Config.Validate(), s.Adapters.Validate())
}

func write(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLayersMergeByNameAndKey(t *testing.T) {
	base := write(t, "base.yaml", "adapters:\n  main:\n    kind: fake\n    url: mem://a\n    password: {env: MAIN_PASSWORD}\n")
	over := write(t, "local.yaml", "adapters:\n  main:\n    retries: 9\n  second:\n    kind: fake\n")
	cfg, err := config.Load[settings](t.Context(), config.Development, config.File(base), config.File(over))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Adapters.Names(); len(got) != 2 || got[0] != "main" || got[1] != "second" {
		t.Fatalf("names = %v", got)
	}
	e, _ := cfg.Adapters.Entry("main")
	got := *e.Options.(*fakeSettings)
	want := fakeSettings{URL: "mem://a", Retries: 9, Password: adapters.Secret{Env: "MAIN_PASSWORD"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("main = %+v, want %+v", got, want)
	}
	e, _ = cfg.Adapters.Entry("second")
	if got := *e.Options.(*fakeSettings); got.URL != "mem://default" || got.Retries != 3 {
		t.Fatalf("second did not get the defaults of its kind: %+v", got)
	}

	// What Marshal prints is read back to the same settings.
	out, err := config.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var back settings
	if err := yaml.Load(out, &back, yaml.WithKnownFields()); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	e, _ = back.Adapters.Entry("main")
	if got := *e.Options.(*fakeSettings); !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip = %+v\n%s", got, out)
	}
}

func TestSectionErrors(t *testing.T) {
	for name, tc := range map[string]struct{ yaml, want string }{
		"unknown key":  {"adapters:\n  main:\n    kind: fake\n    urll: x\n", "urll"},
		"unknown kind": {"adapters:\n  main:\n    kind: nope\n", `no adapter kind "nope"`},
		"no kind":      {"adapters:\n  main:\n    url: x\n", "has no kind"},
		"not a map":    {"adapters:\n  main: fake\n", "mapping with a kind"},
		"invalid":      {"adapters:\n  main:\n    kind: fake\n    url: \"\"\n", "adapters.main: url is empty"},
		"two secrets":  {"adapters:\n  main:\n    kind: fake\n    password: {env: A, file: b}\n", "set one of env, file and command"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := config.Load[settings](t.Context(), config.Development, config.File(write(t, "c.yaml", tc.yaml)))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to hold %q", err, tc.want)
			}
		})
	}
}

func TestOpenSetAndClose(t *testing.T) {
	var s adapters.Settings
	for _, name := range []string{"b", "a"} {
		if err := s.Set(name, "fake", &fakeSettings{URL: "mem://" + name}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Set("x", "nope", &fakeSettings{}); err == nil {
		t.Fatal("Set took an unknown kind")
	}
	set, err := s.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := set.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
	f, err := adapters.As[*fake](set, "a")
	if err != nil || f.settings.URL != "mem://a" {
		t.Fatalf("As = %+v, %v", f, err)
	}
	if _, err := adapters.As[*adapters.SQL](set, "a"); err == nil {
		t.Fatal("As gave a fake as SQL")
	}
	if _, err := adapters.As[*fake](set, "zzz"); err == nil {
		t.Fatal("As found an adapter that is not there")
	}
	closed = nil
	if err := set.Close(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(closed, ",") != "mem://b,mem://a" {
		t.Fatalf("closed = %v, want the last opened first", closed)
	}

	// One that fails closes the ones before it.
	_ = s.Set("c", "fake", &fakeSettings{URL: "mem://broken"})
	closed = nil
	if _, err := s.Open(t.Context()); err == nil || !strings.Contains(err.Error(), "adapters.c (fake)") {
		t.Fatalf("err = %v", err)
	}
	if len(closed) != 2 {
		t.Fatalf("closed = %v, want both open adapters closed", closed)
	}
}

func TestSecret(t *testing.T) {
	t.Setenv("AHTO_TEST_SECRET", "s3")
	file := write(t, "secret", "  from-file\n")
	for name, tc := range map[string]struct {
		secret adapters.Secret
		want   string
		fails  bool
	}{
		"nowhere": {adapters.Secret{}, "", false},
		"env":     {adapters.Secret{Env: "AHTO_TEST_SECRET"}, "s3", false},
		"file":    {adapters.Secret{File: file}, "from-file", false},
		"unset":   {adapters.Secret{Env: "AHTO_TEST_SECRET_UNSET"}, "", true},
		"missing": {adapters.Secret{File: file + ".no"}, "", true},
		"both":    {adapters.Secret{Env: "A", File: "b"}, "", true},
		"command": {adapters.Secret{Command: []string{"printf", "  from-command\n"}}, "from-command", false},
		"silent":  {adapters.Secret{Command: []string{"true"}}, "", true},
		"fails":   {adapters.Secret{Command: []string{"sh", "-c", "echo leaked-secret; exit 3"}}, "", true},
		"no prog": {adapters.Secret{Command: []string{""}}, "", true},
		"env+cmd": {adapters.Secret{Env: "A", Command: []string{"true"}}, "", true},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := tc.secret.Read()
			if got != tc.want || (err != nil) != tc.fails {
				t.Fatalf("Read = %q, %v", got, err)
			}
			if err != nil && strings.Contains(err.Error(), "leaked") {
				t.Fatalf("the error holds what the command printed: %v", err)
			}
		})
	}
}

func TestPoolValidate(t *testing.T) {
	var p adapters.Pool
	p.SetDefaults()
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	p.MaxIdle = p.MaxOpen + 1
	if err := p.Validate(); err == nil {
		t.Fatal("max_idle above max_open passed")
	}
}

package config

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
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

func TestLoadLayers(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "staging.json")
	if err := os.WriteFile(path, []byte(`{"log":{"level":"warn"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	env := Env("AHTO_", lookup(map[string]string{"AHTO_LOG_FORMAT": "console"}))

	cfg, err := Load(ctx, Staging, File(path), env)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Config{Env: Staging, Log: Log{Level: "warn", Format: "console"}}); cfg != want {
		t.Errorf("got %+v, want %+v", cfg, want)
	}

	// A later source wins.
	cfg, err = Load(ctx, Staging, File(path), Func("flags", func(_ context.Context, c *Config) error {
		c.Log.Level = "error"
		return nil
	}))
	if err != nil || cfg.Log.Level != "error" {
		t.Errorf("override: %+v, %v", cfg, err)
	}

	if got, ok := FromContext(WithContext(ctx, cfg)); !ok || got != cfg {
		t.Errorf("context round trip: %+v, %v", got, ok)
	}
}

func TestLoadRefuses(t *testing.T) {
	ctx := context.Background()
	write := func(body string) Source {
		p := filepath.Join(t.TempDir(), "c.json")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return File(p)
	}
	for name, tc := range map[string]struct {
		src  Source
		want string
	}{
		"missing file":      {File(filepath.Join(t.TempDir(), "none.json")), "no such file"},
		"unknown field":     {write(`{"logg":{}}`), "unknown field"},
		"other environment": {write(`{"env":"production"}`), `is for environment "production"`},
		"bad level":         {write(`{"log":{"level":"loud"}}`), "log.level"},
		"bad format":        {Env("X_", lookup(map[string]string{"X_LOG_FORMAT": "xml"})), "log.format"},
	} {
		if _, err := Load(ctx, Development, tc.src); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to contain %q", name, err, tc.want)
		}
	}
}

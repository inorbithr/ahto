package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/0x19/ahto/src/config"
)

// run executes the command line and returns the config it printed, the log
// output and the error.
func run(t *testing.T, args ...string) (config.Config, string, error) {
	t.Helper()
	oldLog, oldCtx := log.Logger, zerolog.DefaultContextLogger
	t.Cleanup(func() { log.Logger, zerolog.DefaultContextLogger = oldLog, oldCtx })

	var out, errOut bytes.Buffer
	cmd := New("test")
	cmd.Writer, cmd.ErrWriter = &out, &errOut
	err := cmd.Run(t.Context(), append([]string{"ahto"}, args...))
	var cfg config.Config
	if err == nil && out.Len() > 0 {
		if jerr := json.Unmarshal(out.Bytes(), &cfg); jerr != nil {
			t.Fatalf("output is not a config: %q", out.String())
		}
	}
	return cfg, errOut.String(), err
}

func TestSettingsOrder(t *testing.T) {
	for _, k := range []string{"ENV", "CONFIG", "LOG_LEVEL", "LOG_FORMAT"} {
		t.Setenv(EnvPrefix+k, "")
	}

	cfg, _, err := run(t, "config")
	if err != nil || cfg != config.Default(config.Development) {
		t.Fatalf("defaults: %+v, %v", cfg, err)
	}

	// File < environment variable < flag.
	path := filepath.Join(t.TempDir(), "prod.json")
	if err := os.WriteFile(path, []byte(`{"log":{"level":"warn","format":"console"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvPrefix+"ENV", "production")
	t.Setenv(EnvPrefix+"CONFIG", path)
	t.Setenv(EnvPrefix+"LOG_FORMAT", "json")
	cfg, _, err = run(t, "--log-level", "debug", "config")
	want := config.Config{Env: config.Production, Log: config.Log{Level: "debug", Format: "json"}}
	if err != nil || cfg != want {
		t.Fatalf("layers: %+v, %v, want %+v", cfg, err, want)
	}

	// --env wins over AHTO_ENV, and the logger is live at the chosen level.
	t.Setenv(EnvPrefix+"CONFIG", "")
	cfg, logs, err := run(t, "--env", "staging", "--log-level", "debug", "config")
	if err != nil || cfg.Env != config.Staging || !strings.Contains(logs, `"message":"config loaded"`) {
		t.Fatalf("env flag: %+v, logs %q, %v", cfg, logs, err)
	}
}

func TestBadSettingsStopTheCommand(t *testing.T) {
	for _, k := range []string{"ENV", "CONFIG", "LOG_LEVEL", "LOG_FORMAT"} {
		t.Setenv(EnvPrefix+k, "")
	}
	for _, args := range [][]string{
		{"--env", "moon", "config"},
		{"--log-level", "loud", "config"},
		{"--config", filepath.Join(t.TempDir(), "none.json"), "config"},
	} {
		if cfg, _, err := run(t, args...); err == nil {
			t.Errorf("%v: accepted, printed %+v", args, cfg)
		}
	}
}

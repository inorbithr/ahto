package settings

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/config"
	settingsv1 "github.com/inorbithr/ahto/src/pb/ahto/settings/v1"
)

type testSettings struct {
	config.Config `yaml:",inline"`
	Listen        string            `yaml:"listen"`
	Peers         []string          `yaml:"peers"`
	Region        string            `yaml:"region"`
	Token         string            `yaml:"token"`
	Adapters      map[string]string `yaml:"adapters"`
}

func (t *testSettings) SetDefaults(env config.Environment) {
	t.Config.SetDefaults(env)
	t.Listen = "127.0.0.1:8080"
}

func (t testSettings) Validate() error { return t.Config.Validate() }

// open builds a service over a config file, the saved file and AHTO_ variables.
func open(t *testing.T, public bool, vars map[string]string) (*Server, string, *[]string) {
	t.Helper()
	dir := t.TempDir()
	file, saved := filepath.Join(dir, "base.yaml"), filepath.Join(dir, "saved", "settings.yaml")
	if err := os.WriteFile(file, []byte("token: hunter2\nadapters: {main: postgres://u:p@h/db}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	lookup := func(k string) (string, bool) { v, ok := vars[k]; return v, ok }
	trace := func(ctx context.Context, candidate []byte) ([]config.Traced, error) {
		layer := config.Optional(saved)
		if candidate != nil {
			layer = config.TextSource(saved, candidate)
		}
		_, traced, err := config.Trace[testSettings](ctx, config.Test, config.File(file), layer, config.Env("AHTO_", lookup))
		return traced, err
	}
	running, err := trace(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var applied []string
	s, err := New(Options{
		Trace: trace, Running: running, SavedFile: saved, Public: public, EnvPrefix: "AHTO_",
		Live: []string{"log.level"},
		Apply: func(_ context.Context, traced []config.Traced) error {
			for _, t := range traced {
				if t.Key() == "log.level" {
					applied = append(applied, config.Text(t.Value))
				}
			}
			return nil
		},
		Locked: map[string]string{"env": "chosen by AHTO_ENV or --env"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return s, saved, &applied
}

func byKey(r *settingsv1.ListSettingsResponse) map[string]*settingsv1.Setting {
	m := map[string]*settingsv1.Setting{}
	for _, s := range r.GetSettings() {
		m[s.GetKey()] = s
	}
	return m
}

func TestListAndSave(t *testing.T) {
	ctx := context.Background()
	s, saved, applied := open(t, false, map[string]string{"AHTO_REGION": "eu"})

	list, err := s.ListSettings(ctx, &settingsv1.ListSettingsRequest{})
	if err != nil || !list.GetWritable() || list.GetSavedFile() != saved || list.GetRestartNeeded() {
		t.Fatalf("list: writable %v file %q restart %v err %v", list.GetWritable(), list.GetSavedFile(), list.GetRestartNeeded(), err)
	}
	got := byKey(list)
	for key, want := range map[string]string{ // value | source | editable | locked
		"listen":    "127.0.0.1:8080|default|true|",
		"peers":     "[]|default|true|",
		"region":    "eu|environment|false|AHTO_REGION is set",
		"log.level": "warn|default|true|",
		"env":       "test|default|false|chosen by AHTO_ENV or --env",
		"adapters":  "{1 entry}|file|false|edit it in the config file",
	} {
		g := got[key]
		if line := strings.Join([]string{g.GetValue(), g.GetSource(), map[bool]string{true: "true", false: "false"}[g.GetEditable()], g.GetLockedReason()}, "|"); line != want {
			t.Errorf("%s = %q, want %q", key, line, want)
		}
	}
	if tok := got["token"]; !tok.GetSecret() || strings.Contains(tok.GetValue(), "hunter2") || !strings.HasPrefix(tok.GetValue(), "sha256:") || tok.GetEditable() {
		t.Errorf("token shown as %+v", tok)
	}

	// One bad value saves nothing.
	_, err = s.UpdateSettings(ctx, &settingsv1.UpdateSettingsRequest{Values: map[string]string{"listen": "0.0.0.0:9000", "log.level": "loud"}})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("bad level: %v", err)
	}
	if _, err := os.Stat(saved); !os.IsNotExist(err) {
		t.Fatalf("saved file written on a refused update: %v", err)
	}
	for _, req := range []*settingsv1.UpdateSettingsRequest{
		{Values: map[string]string{"region": "us"}}, // a variable sets it
		{Values: map[string]string{"token": "x"}},   // a secret
		{Values: map[string]string{"nope": "1"}},    // no such key
		{Values: map[string]string{"env": "production"}},
		{},
	} {
		if _, err := s.UpdateSettings(ctx, req); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%v: %v", req.GetValues(), err)
		}
	}

	// A live key applies now; another waits for a restart.
	resp, err := s.UpdateSettings(ctx, &settingsv1.UpdateSettingsRequest{Values: map[string]string{"listen": "0.0.0.0:9000", "log.level": "debug"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(resp.GetApplied(), ",") != "log.level" || strings.Join(resp.GetRestart(), ",") != "listen" || strings.Join(*applied, ",") != "debug" {
		t.Errorf("applied %v restart %v apply calls %v", resp.GetApplied(), resp.GetRestart(), *applied)
	}
	got = byKey(resp.GetSettings())
	if l := got["listen"]; l.GetValue() != "127.0.0.1:8080" || l.GetNextValue() != "0.0.0.0:9000" || !l.GetPending() || l.GetSource() != "saved" || l.GetSourceFile() != saved {
		t.Errorf("listen after save: %+v", l)
	}
	if l := got["log.level"]; l.GetValue() != "debug" || l.GetPending() || l.GetApply() != "live" {
		t.Errorf("log.level after save: %+v", l)
	}
	if !resp.GetSettings().GetRestartNeeded() {
		t.Error("restart_needed not set")
	}
	if info, err := os.Stat(saved); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("saved file mode: %v, %v", info, err)
	}

	// Taking both keys out removes the file and leaves nothing pending.
	resp, err = s.UpdateSettings(ctx, &settingsv1.UpdateSettingsRequest{Unset: []string{"listen", "log.level"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(saved); !os.IsNotExist(err) {
		t.Errorf("saved file left after unset: %v", err)
	}
	if resp.GetSettings().GetRestartNeeded() {
		for _, x := range resp.GetSettings().GetSettings() {
			if x.GetPending() {
				t.Errorf("still pending: %s %q -> %q", x.GetKey(), x.GetValue(), x.GetNextValue())
			}
		}
	}
}

func TestPublicIsReadOnly(t *testing.T) {
	ctx := context.Background()
	s, saved, _ := open(t, true, nil)
	list, err := s.ListSettings(ctx, &settingsv1.ListSettingsRequest{})
	if err != nil || list.GetWritable() || list.GetReadOnlyReason() == "" || list.GetSavedFile() != "" {
		t.Fatalf("public list: %+v, %v", list, err)
	}
	for _, one := range list.GetSettings() {
		if one.GetSourceFile() != "" {
			t.Errorf("%s names its file on a public gateway", one.GetKey())
		}
	}
	_, err = s.UpdateSettings(ctx, &settingsv1.UpdateSettingsRequest{Values: map[string]string{"listen": "0.0.0.0:1"}})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("public save: %v", err)
	}
	if _, err := os.Stat(saved); !os.IsNotExist(err) {
		t.Errorf("public gateway wrote the saved file: %v", err)
	}
}

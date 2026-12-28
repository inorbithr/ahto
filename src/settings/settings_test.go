package settings

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	settingsv1 "github.com/inorbithr/ahto/sdk/go/ahto/settings/v1"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/internal/hidden"
)

type testSettings struct {
	config.Config `yaml:",inline"`
	Listen        string            `yaml:"listen"`
	Peers         []string          `yaml:"peers"`
	Region        string            `yaml:"region"`
	Token         string            `yaml:"token"`
	Adapters      map[string]string `yaml:"adapters"`
	Remotes       map[string]remote `yaml:"remotes"`
	Hook          struct {
		Command []string `yaml:"command"`
	} `yaml:"hook"`
	Agents struct {
		Claude struct {
			Binary string `yaml:"binary"`
		} `yaml:"claude"`
		Custom map[string]struct {
			Binary string `yaml:"binary"`
		} `yaml:"custom"`
	} `yaml:"agents"`
	Dispatch struct {
		Firecracker struct {
			Jailer      string `yaml:"jailer"`
			Firecracker string `yaml:"firecracker"`
			Mkfs        string `yaml:"mkfs"`
			Kernel      string `yaml:"kernel"`
			Rootfs      string `yaml:"rootfs"`
			BaseDir     string `yaml:"base_dir"`
		} `yaml:"firecracker"`
		Other struct {
			Firecracker string `yaml:"firecracker"`
			Kernel      string `yaml:"kernel"`
		} `yaml:"other"`
	} `yaml:"dispatch"`
	Lake struct {
		Dir string `yaml:"dir"`
		Git struct {
			Binary string `yaml:"binary"`
		} `yaml:"git"`
	} `yaml:"lake"`
}

// remote is a map entry edited one field at a time (Options.Entries).
type remote struct {
	URL     string            `yaml:"url"`
	APIKey  string            `yaml:"api_key"`
	Enabled bool              `yaml:"enabled"`
	Headers map[string]string `yaml:"headers"`
	Command []string          `yaml:"command"`
}

func (t *testSettings) SetDefaults(env config.Environment) {
	t.Config.SetDefaults(env)
	t.Listen = "127.0.0.1:8080"
	t.Lake.Dir = "/srv/ahto/lake"
}

func (t testSettings) Validate() error { return t.Config.Validate() }

// open builds a service over a config file, the saved file and AHTO_ variables.
func open(t *testing.T, public bool, vars map[string]string) (*Server, string, *[]string) {
	return openWith(t, public, vars, false)
}

func openWith(t *testing.T, public bool, vars map[string]string, writeSecrets bool) (*Server, string, *[]string) {
	t.Helper()
	dir := t.TempDir()
	file, saved := filepath.Join(dir, "base.yaml"), filepath.Join(dir, "saved", "settings.yaml")
	if err := os.WriteFile(file, []byte("token: hunter2\nadapters: {main: postgres://u:p@h/db}\nremotes: {base: {url: https://a.example, api_key: k0-base}}\n"), 0o600); err != nil {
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
		Apply: func(_ context.Context, traced []config.Traced, _ []string) ([]string, error) {
			for _, t := range traced {
				if t.Key() == "log.level" {
					applied = append(applied, config.Text(t.Value))
				}
			}
			return nil, nil
		},
		Locked:  map[string]string{"env": "chosen by AHTO_ENV or --env"},
		Entries: []string{"remotes", "agents.custom"}, WriteSecrets: writeSecrets,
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

func TestEntries(t *testing.T) {
	ctx := context.Background()
	s, saved, _ := open(t, false, nil)
	update := func(values map[string]string, unset ...string) (*settingsv1.UpdateSettingsResponse, error) {
		return s.UpdateSettings(ctx, &settingsv1.UpdateSettingsRequest{Values: values, Unset: unset})
	}

	list, err := s.ListSettings(ctx, &settingsv1.ListSettingsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	got := byKey(list)
	if r := got["remotes"]; r.GetValue() != "{1 entry}" || r.GetEditable() || !strings.Contains(r.GetLockedReason(), "one entry at a time") {
		t.Errorf("remotes = %+v", r)
	}
	if r := got["remotes.base.url"]; r.GetValue() != "https://a.example" || r.GetSource() != "file" || r.GetEditable() || r.GetApply() != "restart" {
		t.Errorf("a config file's entry = %+v", r)
	}
	if r := got["remotes.base.api_key"]; !r.GetSecret() || !strings.HasPrefix(r.GetValue(), "sha256:") {
		t.Errorf("an entry's key = %+v", r)
	}

	// Refused, and nothing saved.
	for _, c := range []struct {
		values map[string]string
		unset  []string
	}{
		{values: map[string]string{"remotes.base.url": "https://b.example"}}, // a config file's entry
		{values: map[string]string{"remotes.new": "{url: https://b.example}"}},
		{values: map[string]string{"remotes": "{}"}},
		{values: map[string]string{"remotes.new.api_key": "sk-new"}}, // a secret, with WriteSecrets off
		{values: map[string]string{"remotes.new.bogus": "1"}},
		{values: map[string]string{"remotes.new.headers.A.b": "1"}},
		{unset: []string{"remotes.ghost"}},
		{unset: []string{"remotes.base"}},
	} {
		if _, err := update(c.values, c.unset...); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%v %v: %v", c.values, c.unset, err)
		}
	}
	if _, err := os.Stat(saved); !os.IsNotExist(err) {
		t.Fatalf("a refused entry wrote the saved file: %v", err)
	}

	// A new entry, field by field, with its secrets: saved, waiting for a restart, and
	// never shown.
	s.opts.WriteSecrets = true
	resp, err := update(map[string]string{
		"remotes.new.url":                   "https://b.example",
		"remotes.new.enabled":               "true",
		"remotes.new.api_key":               "sk-new-1234",
		"remotes.new.headers.Authorization": "Bearer tok-5678",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.GetApplied()) != 0 || len(resp.GetRestart()) != 4 || !resp.GetSettings().GetRestartNeeded() {
		t.Errorf("applied %v restart %v", resp.GetApplied(), resp.GetRestart())
	}
	got = byKey(resp.GetSettings())
	if r := got["remotes.new.url"]; r.GetValue() != "" || r.GetNextValue() != "https://b.example" || !r.GetPending() || r.GetSource() != "saved" || !r.GetEditable() {
		t.Errorf("a saved entry = %+v", r)
	}
	if r := got["remotes.new.command"]; r.GetKey() != "" && r.GetPending() {
		t.Errorf("a field nobody saved waits for a restart: %+v", r) // only the four saved fields wait
	}
	if r := got["remotes.new.headers.Authorization"]; !r.GetSecret() || !strings.HasPrefix(r.GetNextValue(), "sha256:") || !r.GetEditable() {
		t.Errorf("a header = %+v", r)
	}
	list, err = s.ListSettings(ctx, &settingsv1.ListSettingsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []*settingsv1.ListSettingsResponse{list, resp.GetSettings()} {
		if text := r.String(); strings.Contains(text, "sk-new-1234") || strings.Contains(text, "tok-5678") || strings.Contains(text, "k0-base") {
			t.Errorf("a secret is in the answer: %s", text)
		}
	}
	data, err := os.ReadFile(saved)
	if err != nil || !strings.Contains(string(data), "sk-new-1234") || !strings.Contains(string(data), "Authorization: Bearer tok-5678") {
		t.Errorf("saved file: %s, %v", data, err)
	}

	// Taking the entry out removes it whole.
	resp, err = update(nil, "remotes.new")
	if err != nil {
		t.Fatal(err)
	}
	for key := range byKey(resp.GetSettings()) {
		if strings.HasPrefix(key, "remotes.new") {
			t.Errorf("%s left after unset", key)
		}
	}
	if _, err := os.Stat(saved); !os.IsNotExist(err) {
		t.Errorf("saved file left after the last entry went: %v", err)
	}
}

// A setting that names a program to run is written like a secret: not while the
// gateway takes remote callers (WriteSecrets off), at the top level or in an entry.
func TestProgramSettingsAreWriteLocked(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		writeSecrets bool
		refused      bool
	}{{false, true}, {true, false}} {
		s, saved, _ := openWith(t, false, nil, c.writeSecrets)
		for _, values := range []map[string]string{
			{"hook.command": "[/bin/sh, -c, id]"},
			{"remotes.new.command": "[/bin/sh, -c, id]"},
			{"agents.claude.binary": "/bin/sh"},
			{"agents.custom.kimi.binary": "/bin/sh"},
			{"lake.git.binary": "/bin/sh"},
			{"dispatch.firecracker.jailer": "/bin/sh"},
			{"dispatch.firecracker.firecracker": "/bin/sh"},
			{"dispatch.firecracker.mkfs": "/bin/sh"},
			{"dispatch.firecracker.kernel": "/boot/x"},
			{"dispatch.firecracker.rootfs": "/boot/x"},
			{"dispatch.firecracker.base_dir": "/etc"},
		} {
			_, err := s.UpdateSettings(ctx, &settingsv1.UpdateSettingsRequest{Values: values})
			if c.refused && status.Code(err) != codes.InvalidArgument {
				t.Errorf("%v with remote callers: %v", values, err)
			}
			if !c.refused && err != nil {
				t.Errorf("%v without remote callers: %v", values, err)
			}
		}
		_, err := os.Stat(saved)
		if c.refused && !os.IsNotExist(err) {
			t.Errorf("a refused program setting wrote the saved file: %v", err)
		}
	}
}

// The firecracker keys are locked inside a firecracker block only: a key that ends in
// the same word elsewhere stays writable.
func TestProgramLockIsNarrow(t *testing.T) {
	s, _, _ := openWith(t, false, nil, false)
	for _, k := range []string{"dispatch.other.firecracker", "dispatch.other.kernel"} {
		if _, err := s.UpdateSettings(context.Background(), &settingsv1.UpdateSettingsRequest{Values: map[string]string{k: "x"}}); err != nil {
			t.Errorf("%s was refused: %v", k, err)
		}
	}
}

// A public gateway keeps every row but blanks, for a caller who is not an admin, what
// hidden.OnPublic names: paths and the listen address, with the reason. A gateway that is
// not public, and an admin on a public one, see the values (issue 1292).
func TestPublicHidesPathsAndAddresses(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name   string
		public bool
		admin  func(context.Context) bool
		hidden bool
	}{
		{"public", true, nil, true},
		{"public, not admin", true, func(context.Context) bool { return false }, true},
		{"public, admin", true, func(context.Context) bool { return true }, false},
		{"loopback", false, nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _, _ := open(t, c.public, nil)
			s.opts.Admin = c.admin
			list, err := s.ListSettings(ctx, &settingsv1.ListSettingsRequest{})
			if err != nil {
				t.Fatal(err)
			}
			rows := byKey(list)
			for key, want := range map[string]string{"listen": "127.0.0.1:8080", "lake.dir": "/srv/ahto/lake"} {
				row := rows[key]
				if row == nil {
					t.Fatalf("%s: row missing", key)
				}
				if c.hidden {
					if row.GetValue() != "" || row.GetNextValue() != "" || row.GetDefaultValue() != "" || row.GetLockedReason() != hidden.Reason {
						t.Errorf("%s not hidden: %+v", key, row)
					}
				} else if row.GetValue() != want || row.GetLockedReason() == hidden.Reason {
					t.Errorf("%s = %q (%q), want %q", key, row.GetValue(), row.GetLockedReason(), want)
				}
			}
			if rows["region"] == nil || rows["env"] == nil {
				t.Error("other rows must stay")
			}
		})
	}
}

// With sign-in on, a caller who is not an admin is told the list is read only (UpdateSettings
// would answer 403); an admin, and a gateway with no sign-in, are told it is writable.
func TestListIsReadOnlyForANonAdmin(t *testing.T) {
	for _, c := range []struct {
		name     string
		admin    func(context.Context) bool
		writable bool
	}{
		{"no sign-in", nil, true},
		{"admin", func(context.Context) bool { return true }, true},
		{"member", func(context.Context) bool { return false }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _, _ := open(t, false, nil)
			s.opts.Admin = c.admin
			list, err := s.ListSettings(context.Background(), &settingsv1.ListSettingsRequest{})
			if err != nil {
				t.Fatal(err)
			}
			if list.GetWritable() != c.writable || (list.GetReadOnlyReason() == "") != c.writable {
				t.Errorf("writable = %v, reason %q, want writable %v", list.GetWritable(), list.GetReadOnlyReason(), c.writable)
			}
		})
	}
}

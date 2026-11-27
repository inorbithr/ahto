// Package settings serves the settings service (ahto.settings.v1): every setting of the
// running gateway with the value in effect and where it came from, and saving changes to
// the saved settings file (atlas/rfc/0011-settings-saved-from-the-ui.md).
//
// The saved file is one config layer, read after the config files and before the AHTO_
// variables and the flags. UpdateSettings writes only that file, so a key a variable or a
// flag sets is locked here. There is no sign-in; a public gateway refuses every save.
package settings

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"go.yaml.in/yaml/v4"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/internal/digest"
	"github.com/inorbithr/ahto/src/pb"
	settingsv1 "github.com/inorbithr/ahto/src/pb/ahto/settings/v1"
	"github.com/inorbithr/ahto/src/protocol"
)

// Name is the service's name on the gateway.
const Name = "settings"

// Where a setting's value comes from.
const (
	SourceDefault     = "default"
	SourceFile        = "file"
	SourceSaved       = "saved"
	SourceEnvironment = "environment"
	SourceFlag        = "flag"
)

// When a change takes effect.
const (
	ApplyLive    = "live"
	ApplyRestart = "restart"
)

// Options configure the service. Trace and Running are required.
type Options struct {
	// Trace loads the settings from the same places the program read them. A nil
	// candidate reads the saved file from disk; any other candidate, empty included, is
	// read as the saved file's text instead, to check a change before it is written.
	Trace func(ctx context.Context, candidate []byte) ([]config.Traced, error)
	// Running are the settings in effect, as traced when the program started.
	Running []config.Traced
	// SavedFile is the saved settings file. Empty means saving is off.
	SavedFile string
	// Public refuses every save and leaves file paths out of the answers.
	Public bool
	// EnvPrefix names the variable of each key: AHTO_ makes protocol.listen
	// AHTO_PROTOCOL_LISTEN.
	EnvPrefix string
	// Live are the keys a change applies to at once, through Apply. Every other key
	// waits for a restart.
	Live []string
	// Apply puts the live keys of the traced settings into effect.
	Apply func(ctx context.Context, traced []config.Traced) error
	// Locked are keys never changed here, with the reason shown for each.
	Locked map[string]string
}

// Server implements settingsv1.SettingsServiceServer.
type Server struct {
	settingsv1.UnimplementedSettingsServiceServer

	opts Options
	mu   sync.Mutex
	// running is the value in effect by key, as Text renders it.
	running map[string]string
}

// New returns the service.
func New(opts Options) (*Server, error) {
	if opts.Trace == nil {
		return nil, errors.New("settings: Trace is required")
	}
	s := &Server{opts: opts, running: map[string]string{}}
	for _, t := range opts.Running {
		s.running[t.Key()] = config.Text(t.Value)
	}
	return s, nil
}

// Local is the service as the gateway serves it in this process.
func (s *Server) Local() (protocol.Local, error) {
	files, err := pb.Files()
	if err != nil {
		return protocol.Local{}, err
	}
	return protocol.Local{Name: Name, Desc: &settingsv1.SettingsService_ServiceDesc, Impl: s, Files: files}, nil
}

// readOnly says why saving is off, or "" when it is on.
func (s *Server) readOnly() string {
	switch {
	case s.opts.Public:
		return "settings are read only on a public gateway"
	case s.opts.SavedFile == "":
		return "no saved settings file: set " + s.opts.EnvPrefix + "SETTINGS_FILE"
	}
	return ""
}

// ListSettings lists every setting.
func (s *Server) ListSettings(ctx context.Context, _ *settingsv1.ListSettingsRequest) (*settingsv1.ListSettingsResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	traced, err := s.opts.Trace(ctx, nil)
	if err != nil {
		return nil, s.failed(err)
	}
	return s.list(traced), nil
}

// UpdateSettings checks every value together, writes the saved file and applies the live
// keys.
func (s *Server) UpdateSettings(ctx context.Context, req *settingsv1.UpdateSettingsRequest) (*settingsv1.UpdateSettingsResponse, error) {
	if why := s.readOnly(); why != "" {
		return nil, status.Error(codes.FailedPrecondition, why)
	}
	if len(req.GetValues()) == 0 && len(req.GetUnset()) == 0 {
		return nil, status.Error(codes.InvalidArgument, "settings: nothing to change")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	before, err := s.opts.Trace(ctx, nil)
	if err != nil {
		return nil, s.failed(err)
	}
	byKey := map[string]config.Traced{}
	for _, t := range before {
		byKey[t.Key()] = t
	}
	values := map[string]any{}
	var changed []string
	for key, text := range req.GetValues() {
		t, ok := byKey[key]
		if !ok {
			return nil, status.Errorf(codes.InvalidArgument, "settings: %s: no such setting", key)
		}
		if why := s.locked(t); why != "" {
			return nil, status.Errorf(codes.InvalidArgument, "settings: %s: %s", key, why)
		}
		var v any
		if err := yaml.Load([]byte(text), &v); err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "settings: %s: %v", key, err)
		}
		if _, list := v.([]any); t.Kind() == config.List && v != nil && !list {
			return nil, status.Errorf(codes.InvalidArgument, "settings: %s: a list is expected, for example [a, b]", key)
		}
		values[key] = v
		changed = append(changed, key)
	}
	for _, key := range req.GetUnset() {
		t, ok := byKey[key]
		if !ok {
			return nil, status.Errorf(codes.InvalidArgument, "settings: %s: no such setting", key)
		}
		if why := s.locked(t); why != "" {
			return nil, status.Errorf(codes.InvalidArgument, "settings: %s: %s", key, why)
		}
		changed = append(changed, key)
	}

	old, err := os.ReadFile(s.opts.SavedFile)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, s.failed(err)
	}
	next, err := config.Edit(old, values, req.GetUnset())
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "settings: the saved file does not read: %v", err)
	}
	if next == nil {
		next = []byte{} // nothing left to save; nil would make Trace read the old file
	}
	after, err := s.opts.Trace(ctx, next)
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "settings: %v", err)
	}
	if err := write(s.opts.SavedFile, next); err != nil {
		return nil, s.failed(err)
	}

	resp := &settingsv1.UpdateSettingsResponse{}
	slices.Sort(changed)
	changed = slices.Compact(changed)
	for _, key := range changed {
		if slices.Contains(s.opts.Live, key) {
			resp.Applied = append(resp.Applied, key)
		} else {
			resp.Restart = append(resp.Restart, key)
		}
	}
	if len(resp.Applied) > 0 && s.opts.Apply != nil {
		if err := s.opts.Apply(ctx, after); err != nil {
			return nil, s.failed(fmt.Errorf("saved, but applying failed: %w", err))
		}
		for _, t := range after {
			if slices.Contains(resp.Applied, t.Key()) {
				s.running[t.Key()] = config.Text(t.Value)
			}
		}
	}
	resp.Settings = s.list(after)
	return resp, nil
}

// failed hides the cause on a public gateway, where it may name paths on the host.
func (s *Server) failed(err error) error {
	if s.opts.Public {
		return status.Error(codes.Internal, "settings: cannot read the settings")
	}
	return status.Errorf(codes.Internal, "settings: %v", err)
}

func (s *Server) list(traced []config.Traced) *settingsv1.ListSettingsResponse {
	out := &settingsv1.ListSettingsResponse{ReadOnlyReason: s.readOnly()}
	out.Writable = out.ReadOnlyReason == ""
	if !s.opts.Public {
		out.SavedFile = s.opts.SavedFile
	}
	for _, t := range traced {
		key := t.Key()
		one := &settingsv1.Setting{
			Key:    key,
			Source: s.source(t.Layer),
			Env:    s.env(key),
			Apply:  ApplyRestart,
			Kind:   string(t.Kind()),
			Secret: secret(key),
		}
		if slices.Contains(s.opts.Live, key) {
			one.Apply = ApplyLive
		}
		if !s.opts.Public && (one.Source == SourceFile || one.Source == SourceSaved) {
			one.SourceFile = t.Layer
		}
		next := config.Text(t.Value)
		running, ok := s.running[key]
		if !ok {
			running = next
		}
		one.Pending = running != next
		one.Value, one.NextValue, one.DefaultValue = s.show(t, running), s.show(t, next), s.show(t, config.Text(t.Default))
		if t.Kind() == config.Map {
			one.Value, one.NextValue, one.DefaultValue = entries(t.Value), entries(t.Value), entries(t.Default)
			one.Pending = false
		}
		one.LockedReason = s.locked(t)
		one.Editable = one.LockedReason == ""
		out.RestartNeeded = out.RestartNeeded || one.Pending
		out.Settings = append(out.Settings, one)
	}
	return out
}

// show prints a value, or its fingerprint when it is a secret.
func (s *Server) show(t config.Traced, text string) string {
	if !secret(t.Key()) || text == "" || text == "''" || text == `""` {
		return text
	}
	return digest.Tagged(6, []byte(text))
}

// entries summarises a map: its values may hold addresses and passwords.
func entries(v any) string {
	m, _ := v.(map[string]any)
	switch len(m) {
	case 0:
		return "{}"
	case 1:
		return "{1 entry}"
	default:
		return fmt.Sprintf("{%d entries}", len(m))
	}
}

func (s *Server) locked(t config.Traced) string {
	key := t.Key()
	if why, ok := s.opts.Locked[key]; ok {
		return why
	}
	switch s.source(t.Layer) {
	case SourceEnvironment:
		return s.env(key) + " is set"
	case SourceFlag:
		return "set by a command line flag"
	}
	switch {
	case secret(key):
		return "a secret: set it in the config file or " + s.env(key)
	case !t.Plain():
		return "edit it in the config file"
	}
	return ""
}

func (s *Server) source(layer string) string {
	switch {
	case layer == "":
		return SourceDefault
	case layer == s.opts.SavedFile:
		return SourceSaved
	case strings.HasPrefix(layer, "environment "):
		return SourceEnvironment
	case layer == "flags":
		return SourceFlag
	}
	return SourceFile
}

func (s *Server) env(key string) string {
	return s.opts.EnvPrefix + strings.ToUpper(strings.NewReplacer(".", "_", "-", "_").Replace(key))
}

// secret reports a key whose value must never be shown.
func secret(key string) bool {
	last := key[strings.LastIndex(key, ".")+1:]
	for _, end := range []string{"password", "secret", "token", "dsn", "ssh_command", "api_key"} {
		if strings.HasSuffix(last, end) {
			return true
		}
	}
	return false
}

// write replaces path with data in one step, readable by its owner only. Empty data
// removes the file.
func write(path string, data []byte) error {
	if len(data) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".settings-*.yaml")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

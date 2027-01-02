// Package settings serves the settings service (ahto.settings.v1): every setting of the
// running gateway with the value in effect and where it came from, and saving changes to
// the saved settings file (atlas/rfc/0011-settings-saved-from-the-ui.md).
//
// The saved file is one config layer, read after the config files and before the AHTO_
// variables and the flags. UpdateSettings writes only that file, so a key a variable or a
// flag sets is locked here. There is no sign-in; a public gateway refuses every save.
package settings

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"

	"go.yaml.in/yaml/v4"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/sdk/go"
	settingsv1 "github.com/inorbithr/ahto/sdk/go/ahto/settings/v1"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/internal/atomicfile"
	"github.com/inorbithr/ahto/src/internal/digest"
	"github.com/inorbithr/ahto/src/internal/hidden"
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
	// Admin, when set, says whether the caller of ctx is an admin with sign-in on: on a
	// public gateway an admin still sees the paths, addresses and token sources that
	// hidden.OnPublic blanks for anyone else. Nil means no caller is.
	Admin func(ctx context.Context) bool
	// SignIn, when set, says whether sign-in is on now: only then does a change need an admin. Nil
	// means it is on when Admin is set.
	SignIn func() bool
	// EnvPrefix names the variable of each key: AHTO_ makes protocol.listen
	// AHTO_PROTOCOL_LISTEN.
	EnvPrefix string
	// Live are the keys a change applies to at once, through Apply. Every other key
	// waits for a restart.
	Live []string
	// Apply puts the live keys of the traced settings into effect; changed are the live keys
	// of this save. wait names those of them that this time need a restart after all. After an
	// error nothing of the save is in effect and the saved file is put back as it was.
	Apply func(ctx context.Context, traced []config.Traced, changed []string) (wait []string, err error)
	// FileLock is held while the saved file is read, changed and written, and not during
	// Apply: a second writer of the file in this process holds the same one. Nil means there
	// is no second writer.
	FileLock sync.Locker
	// InEffect are the keys another service changes too (it saves the file itself and puts the
	// change into effect), with the way to ask for the value that holds now, as Text renders
	// it. next is the value of the file: a list with defaults of its own answers it when it is
	// what holds.
	InEffect map[string]func(next string) string
	// Locked are keys never changed here, with the reason shown for each.
	Locked map[string]string
	// Entries are maps edited one entry at a time, for example agents.custom: each field
	// of an entry is its own row, <map>.<entry>.<field>, and a field that is a map
	// (headers, env) gives a row per key. An entry is saved only while the saved file
	// holds it whole; one a config file sets is edited there.
	Entries []string
	// WriteSecrets lets a secret be saved. It is still never shown: the answers give its
	// fingerprint only. Off, a secret is set in the config file or its variable. A setting
	// that names a program to run (a key called command) is written under the same rule.
	WriteSecrets bool
	// Caller decides who may change the gateway: UpdateSettings calls it first and returns
	// its error as it is (the cli builds Restart on the same function). It answers the
	// caller's id ("" when none is known). Nil allows every caller Authorize and the write
	// gate let through.
	Caller func(ctx context.Context) (person string, err error)
	// RestartBlocked says why this gateway cannot restart itself ("" when it can): not run
	// by `ahto serve`, or a platform that cannot replace a running program. Nil means it
	// cannot restart. Public mode and a caller that is not an admin are refused here, not
	// there.
	RestartBlocked func() string
	// Restart begins the restart and answers what supervises the gateway. It answers at
	// once; the process leaves after the reply is sent. Calling it again while it
	// restarts does nothing more. An error is returned to the caller as it is.
	Restart func(ctx context.Context) (supervisor string, err error)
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
	if opts.FileLock == nil {
		opts.FileLock = &sync.Mutex{}
	}
	s := &Server{opts: opts, running: map[string]string{}}
	for _, t := range opts.Running {
		s.running[t.Key()] = config.Text(t.Value)
		if s.isEntries(t.Key()) {
			for _, r := range entryRows(t) {
				s.running[r.key] = r.text()
			}
		}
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

// restartBlocked says why the gateway cannot restart, or "" when it can.
func (s *Server) restartBlocked() string {
	switch {
	case s.opts.Public:
		return "a public gateway cannot be restarted from here"
	case s.opts.RestartBlocked == nil:
		return "this gateway is not run by `ahto serve`"
	}
	return s.opts.RestartBlocked()
}

// RestartGateway starts a restart of the gateway process. The reply goes out first.
func (s *Server) RestartGateway(ctx context.Context, _ *settingsv1.RestartGatewayRequest) (*settingsv1.RestartGatewayResponse, error) {
	if why := s.restartBlocked(); why != "" {
		return nil, status.Error(codes.FailedPrecondition, "settings: "+why)
	}
	sup, err := s.opts.Restart(ctx)
	if err != nil {
		return nil, err
	}
	return &settingsv1.RestartGatewayResponse{Restarting: true, Supervisor: sup}, nil
}

// ListSettings lists every setting.
func (s *Server) ListSettings(ctx context.Context, _ *settingsv1.ListSettingsRequest) (*settingsv1.ListSettingsResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	traced, err := s.opts.Trace(ctx, nil)
	if err != nil {
		return nil, s.failed(err)
	}
	saved, err := s.readSaved()
	if err != nil {
		return nil, s.failed(err)
	}
	return s.list(ctx, traced, saved), nil
}

// UpdateSettings checks every value together, writes the saved file and applies the live
// keys.
func (s *Server) UpdateSettings(ctx context.Context, req *settingsv1.UpdateSettingsRequest) (*settingsv1.UpdateSettingsResponse, error) {
	if why := s.readOnly(); why != "" {
		return nil, status.Error(codes.FailedPrecondition, why)
	}
	if s.opts.Caller != nil {
		if _, err := s.opts.Caller(ctx); err != nil {
			return nil, err
		}
	}
	if len(req.GetValues()) == 0 && len(req.GetUnset()) == 0 {
		return nil, status.Error(codes.InvalidArgument, "settings: nothing to change")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	e, err := s.save(ctx, req)
	if err != nil {
		return nil, err
	}
	after, changed := e.after, e.changed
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
		wait, err := s.opts.Apply(ctx, after, resp.Applied)
		if err != nil {
			if back := s.putBack(e); back != nil {
				return nil, s.failed(fmt.Errorf("saved, but applying failed: %w; the saved file could not be put back: %w", err, back))
			}
			if !s.opts.Public && protocol.Reason(err) != "" { // the caller reads the reason and its metadata
				return nil, protocol.Prefix("settings: not saved, applying failed: ", err)
			}
			return nil, s.failed(fmt.Errorf("not saved, applying failed: %w", err))
		}
		if len(wait) > 0 {
			resp.Applied = slices.DeleteFunc(resp.Applied, func(k string) bool { return slices.Contains(wait, k) })
			resp.Restart = append(resp.Restart, wait...)
			slices.Sort(resp.Restart)
		}
		for _, t := range after {
			if slices.Contains(resp.Applied, t.Key()) {
				s.running[t.Key()] = config.Text(t.Value)
			}
		}
	}
	saved, err := tree(e.Next)
	if err != nil {
		return nil, s.failed(err)
	}
	resp.Settings = s.list(ctx, after, saved)
	return resp, nil
}

// edit is one save of the settings file: what was there, what is there now, and the settings
// that come out of it.
type edit struct {
	Edit
	after   []config.Traced
	changed []string
}

// save checks the change and writes the file, under the file's lock from the read to the write.
func (s *Server) save(ctx context.Context, req *settingsv1.UpdateSettingsRequest) (edit, error) {
	s.opts.FileLock.Lock()
	defer s.opts.FileLock.Unlock()
	before, err := s.opts.Trace(ctx, nil)
	if err != nil {
		return edit{}, s.failed(err)
	}
	byKey := map[string]config.Traced{}
	for _, t := range before {
		byKey[t.Key()] = t
	}
	old, err := os.ReadFile(s.opts.SavedFile)
	existed := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return edit{}, s.failed(err)
	}
	saved, err := tree(old)
	if err != nil {
		return edit{}, status.Errorf(codes.InvalidArgument, "settings: the saved file does not read: %v", err)
	}
	values := map[string]any{}
	var changed []string
	for key, text := range req.GetValues() {
		t, err := s.writable(byKey, saved, key, false)
		if err != nil {
			return edit{}, err
		}
		var v any
		if err := yaml.Load([]byte(text), &v); err != nil {
			return edit{}, status.Errorf(codes.InvalidArgument, "settings: %s: %v", key, err)
		}
		if _, list := v.([]any); t.Kind() == config.List && v != nil && !list {
			return edit{}, status.Errorf(codes.InvalidArgument, "settings: %s: a list is expected, for example [a, b]", key)
		}
		values[key] = v
		changed = append(changed, key)
	}
	for _, key := range req.GetUnset() {
		if _, err := s.writable(byKey, saved, key, true); err != nil {
			return edit{}, err
		}
		changed = append(changed, key)
	}

	next, err := config.Edit(old, values, req.GetUnset())
	if err != nil {
		return edit{}, status.Errorf(codes.InvalidArgument, "settings: the saved file does not read: %v", err)
	}
	if next == nil {
		next = []byte{} // nothing left to save; nil would make Trace read the old file
	}
	after, err := s.opts.Trace(ctx, next)
	if err != nil {
		return edit{}, status.Errorf(codes.InvalidArgument, "settings: %v", err)
	}
	if err := WriteFile(s.opts.SavedFile, next); err != nil {
		return edit{}, s.failed(err)
	}

	return edit{Edit: Edit{Old: old, Existed: existed, Next: next}, after: after, changed: changed}, nil
}

// Edit is one write of the saved file: what it held before (Existed false: there was none)
// and what was written.
type Edit struct {
	Old, Next []byte
	Existed   bool
}

// PutBack undoes the write of path when what it said did not come into effect, so the next
// start does what the running gateway does. A file another writer changed since is left alone.
// The caller holds the file's lock.
func (e Edit) PutBack(path string) error {
	now, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(now, e.Next) {
		return errors.New("it was changed again since")
	}
	if !e.Existed {
		return os.Remove(path)
	}
	return WriteFile(path, e.Old)
}

// putBack is PutBack under the file's lock.
func (s *Server) putBack(e edit) error {
	s.opts.FileLock.Lock()
	defer s.opts.FileLock.Unlock()
	return e.PutBack(s.opts.SavedFile)
}

// failed hides the cause on a public gateway, where it may name paths on the host.
func (s *Server) failed(err error) error {
	if s.opts.Public {
		return status.Error(codes.Internal, "settings: cannot read the settings")
	}
	return status.Errorf(codes.Internal, "settings: %v", err)
}

// writable answers the setting a change to key falls under, or why it cannot change. A
// key of an entry (Options.Entries) answers its map's setting.
func (s *Server) writable(byKey map[string]config.Traced, saved map[string]any, key string, unset bool) (config.Traced, error) {
	if t, ok := byKey[key]; ok {
		if why := s.locked(t); why != "" {
			return t, status.Errorf(codes.InvalidArgument, "settings: %s: %s", key, why)
		}
		return t, nil
	}
	mapKey, entry, ok := s.entryOf(key)
	if !ok {
		return config.Traced{}, status.Errorf(codes.InvalidArgument, "settings: %s: no such setting", key)
	}
	t := byKey[mapKey]
	if key == entry && !unset {
		return t, status.Errorf(codes.InvalidArgument, "settings: %s: set its fields one by one, for example %s.enabled", key, key)
	}
	if strings.Count(key, ".") > strings.Count(entry, ".")+2 {
		return t, status.Errorf(codes.InvalidArgument, "settings: %s: no such setting", key)
	}
	if unset && !holds(t, entry) && !inTree(saved, entry) {
		return t, status.Errorf(codes.InvalidArgument, "settings: %s: no such entry", entry)
	}
	if why := s.entryLocked(t, saved, entry, key); why != "" {
		return t, status.Errorf(codes.InvalidArgument, "settings: %s: %s", key, why)
	}
	return config.Traced{Field: config.Field{Path: strings.Split(key, "."), Type: reflect.TypeFor[any]()}}, nil
}

// inEffect is the value of key that holds now, as Text renders it. next is the file's.
func (s *Server) inEffect(key, next string) (string, bool) {
	if f := s.opts.InEffect[key]; f != nil {
		return f(next), true
	}
	v, ok := s.running[key]
	return v, ok
}

// needsAdmin says whether sign-in is on and the caller of ctx is not an admin.
func (s *Server) needsAdmin(ctx context.Context) bool {
	return s.opts.Admin != nil && (s.opts.SignIn == nil || s.opts.SignIn()) && !s.opts.Admin(ctx)
}

func (s *Server) list(ctx context.Context, traced []config.Traced, saved map[string]any) *settingsv1.ListSettingsResponse {
	out := &settingsv1.ListSettingsResponse{ReadOnlyReason: s.readOnly()}
	if out.ReadOnlyReason == "" && s.needsAdmin(ctx) {
		// Sign-in is on and the caller is not an admin: UpdateSettings is NEED_ADMIN and would
		// answer 403, so the page must not offer a control that always fails.
		out.ReadOnlyReason = "only an admin changes settings"
	}
	out.Writable = out.ReadOnlyReason == ""
	out.RestartBlockedReason = s.restartBlocked()
	if out.RestartBlockedReason == "" && s.needsAdmin(ctx) {
		out.RestartBlockedReason = "only an admin restarts the gateway"
	}
	out.CanRestart = out.RestartBlockedReason == ""
	if !s.opts.Public {
		out.SavedFile = s.opts.SavedFile
	}
	hide := s.opts.Public && (s.opts.Admin == nil || !s.opts.Admin(ctx))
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
		running, ok := s.inEffect(key, next)
		if !ok {
			running = next
		}
		one.Pending = running != next
		one.Value, one.NextValue, one.DefaultValue = s.show(t, running), s.show(t, next), s.show(t, config.Text(t.Default))
		if t.Kind() == config.Map {
			one.Value, one.NextValue, one.DefaultValue = entries(t.Value), entries(t.Value), entries(t.Default)
			one.Pending = s.isEntries(key) && one.Pending // a saved entry waits for a restart
		}
		one.LockedReason = s.locked(t)
		one.Editable = one.LockedReason == ""
		if hide {
			s.hide(one)
		}
		out.RestartNeeded = out.RestartNeeded || one.Pending
		out.Settings = append(out.Settings, one)
		if s.isEntries(key) {
			out.Settings = append(out.Settings, s.entryList(t, saved, hide)...)
		}
	}
	return out
}

// hide blanks the values of a row that hidden.OnPublic names, keeping the row and saying
// why in locked_reason. The row's Pending flag is kept: it does not show a value.
func (s *Server) hide(one *settingsv1.Setting) {
	if hidden.OnPublic(one.GetKey(), one.GetValue()+" "+one.GetNextValue()+" "+one.GetDefaultValue()) == "" {
		return
	}
	one.Value, one.NextValue, one.DefaultValue = "", "", ""
	one.Editable, one.LockedReason = false, hidden.Reason
}

// entryList lists the rows of the entries of the map t (Options.Entries). Each applies
// after a restart.
func (s *Server) entryList(t config.Traced, saved map[string]any, hide bool) []*settingsv1.Setting {
	var out []*settingsv1.Setting
	for _, r := range entryRows(t) {
		one := &settingsv1.Setting{
			Key:    r.key,
			Source: s.source(t.Layer),
			Apply:  ApplyRestart,
			Kind:   string(config.Scalar),
			Secret: secret(r.key),
		}
		if _, list := r.value.([]any); list {
			one.Kind = string(config.List)
		}
		switch {
		case inTree(saved, r.entry):
			one.Source = SourceSaved
			if !s.opts.Public {
				one.SourceFile = s.opts.SavedFile
			}
		case one.Source == SourceSaved || one.Source == SourceDefault:
			one.Source = SourceFile // an earlier config file holds the entry
		}
		next := r.text()
		running, ok := s.running[r.key]
		if !ok && !inTree(saved, r.key) {
			running = next // a default the new entry gets, not a change anyone saved: nothing waits
		}
		one.Pending = running != next
		one.Value, one.NextValue = s.showKey(r.key, running), s.showKey(r.key, next)
		one.LockedReason = s.entryLocked(t, saved, r.entry, r.key)
		one.Editable = one.LockedReason == ""
		if hide {
			s.hide(one)
		}
		out = append(out, one)
	}
	return out
}

// entryRow is one field of an entry, or one key of a field that is a map.
type entryRow struct {
	key, entry string
	value      any
}

func (r entryRow) text() string {
	if r.value == nil {
		return ""
	}
	return config.Text(r.value)
}

// entryRows lists the fields of every entry of the map t, sorted.
func entryRows(t config.Traced) []entryRow {
	m, _ := t.Value.(map[string]any)
	var out []entryRow
	for _, name := range slices.Sorted(maps.Keys(m)) {
		entry := t.Key() + "." + name
		fields, _ := m[name].(map[string]any)
		for _, f := range slices.Sorted(maps.Keys(fields)) {
			sub, isMap := fields[f].(map[string]any)
			if !isMap {
				out = append(out, entryRow{key: entry + "." + f, entry: entry, value: fields[f]})
				continue
			}
			for _, k := range slices.Sorted(maps.Keys(sub)) {
				out = append(out, entryRow{key: entry + "." + f + "." + k, entry: entry, value: sub[k]})
			}
		}
	}
	return out
}

// isEntries reports a map of Options.Entries.
func (s *Server) isEntries(key string) bool { return slices.Contains(s.opts.Entries, key) }

// entryOf finds the map of Options.Entries key falls under and the entry's own key.
func (s *Server) entryOf(key string) (mapKey, entry string, ok bool) {
	for _, m := range s.opts.Entries {
		rest, found := strings.CutPrefix(key, m+".")
		if !found {
			continue
		}
		if name, _, _ := strings.Cut(rest, "."); name != "" {
			return m, m + "." + name, true
		}
	}
	return "", "", false
}

// entryLocked says why key, a field of entry in the map t, cannot change, or "".
func (s *Server) entryLocked(t config.Traced, saved map[string]any, entry, key string) string {
	if why := s.fixed(t); why != "" {
		return why
	}
	if holds(t, entry) && !inTree(saved, entry) {
		return "set in a config file: edit it there"
	}
	if why := s.withheld(key); why != "" {
		return why + " in the config file"
	}
	return ""
}

// withheld says why key is not written while the gateway takes remote callers
// (Options.WriteSecrets off), or "": a secret, or a setting that names a program to run.
func (s *Server) withheld(key string) string {
	switch {
	case s.opts.WriteSecrets:
		return ""
	case secret(key):
		return "a secret: set it"
	case runsProgram(key):
		return "it names a program to run: set it"
	}
	return ""
}

// runsProgram reports a key that names a program the gateway runs, or what a sandbox
// boots: one called command or binary, such as decide.human.command,
// agents.mcp.servers.<name>.command, agents.<name>.binary or lake.git.binary, or the
// jailer, firecracker, mkfs, kernel, rootfs and base_dir of a firecracker block.
func runsProgram(key string) bool {
	i := strings.LastIndex(key, ".")
	last := key[i+1:]
	switch last {
	case "command", "binary":
		return true
	case "jailer", "firecracker", "mkfs", "kernel", "rootfs", "base_dir":
		return strings.HasPrefix(key[:max(i, 0)]+".", "firecracker.") || strings.Contains(key[:max(i, 0)]+".", ".firecracker.")
	}
	return false
}

// holds reports an entry of the map t that the loaded settings hold.
func holds(t config.Traced, entry string) bool {
	m, _ := t.Value.(map[string]any)
	_, ok := m[entry[len(t.Key())+1:]]
	return ok
}

// readSaved reads the saved file as a tree; nothing when it is absent.
func (s *Server) readSaved() (map[string]any, error) {
	if s.opts.SavedFile == "" {
		return nil, nil
	}
	data, err := os.ReadFile(s.opts.SavedFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return tree(data)
}

// tree reads a YAML document as nested maps.
func tree(data []byte) (map[string]any, error) {
	m := map[string]any{}
	if len(data) == 0 {
		return m, nil
	}
	if err := yaml.Load(data, &m); err != nil {
		return nil, err
	}
	return m, nil
}

// inTree reports whether the dotted key is in the tree.
func inTree(m map[string]any, key string) bool {
	_, ok := config.At(m, strings.Split(key, "."))
	return ok
}

// show prints a value, or its fingerprint when it is a secret.
func (s *Server) show(t config.Traced, text string) string { return s.showKey(t.Key(), text) }

func (s *Server) showKey(key, text string) string {
	if !secret(key) || text == "" || text == "''" || text == `""` {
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
	if why := s.fixed(t); why != "" {
		return why
	}
	switch {
	case s.isEntries(key):
		return "change one entry at a time: " + key + ".<name>.<field>"
	case s.withheld(key) != "":
		return s.withheld(key) + " in the config file or " + s.env(key)
	case !t.Plain():
		return "edit it in the config file"
	}
	return ""
}

// fixed says why a key is never changed here: Options.Locked, or a variable or a flag
// sets it.
func (s *Server) fixed(t config.Traced) string {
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

// secret reports a key whose value must never be shown: one whose name ends like a
// secret, or headers or env below the top level, which carry tokens.
func secret(key string) bool {
	parts := strings.Split(key, ".")
	for _, p := range parts[1:] {
		if p == "headers" || p == "env" {
			return true
		}
	}
	last := parts[len(parts)-1]
	for _, end := range []string{"password", "secret", "token", "dsn", "ssh_command", "api_key"} {
		if strings.HasSuffix(last, end) {
			return true
		}
	}
	return false
}

// WriteFile replaces path with data in one step, readable by its owner only. Empty data
// removes the file.
func WriteFile(path string, data []byte) error {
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
	return atomicfile.Write(path, data)
}

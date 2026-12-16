package settings

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/config"
)

// Saved is the list the saved file holds at key, nothing when it holds none. A list of
// maps (a setting that is not plain) is changed through EditList, not UpdateSettings.
func (s *Server) Saved(_ context.Context, key string) ([]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	saved, err := s.readSaved()
	if err != nil {
		return nil, s.failed(err)
	}
	v, _ := config.At(saved, strings.Split(key, "."))
	l, _ := v.([]any)
	return l, nil
}

// EditList changes the list the saved file holds at key: a list setting that
// UpdateSettings cannot edit because its items are maps (monitors.items). edit gets the
// saved items and answers the new ones; an error from it is returned as it is. The change
// is checked with every layer before it is written, under the same rules as UpdateSettings:
// no saving on a public gateway or without a saved file, the Caller gate first, and a key a
// variable or a flag sets is refused. A list left empty is taken out of the file.
func (s *Server) EditList(ctx context.Context, key string, edit func(saved []any) ([]any, error)) error {
	if why := s.readOnly(); why != "" {
		return status.Error(codes.FailedPrecondition, why)
	}
	if s.opts.Caller != nil {
		if _, err := s.opts.Caller(ctx); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	before, err := s.opts.Trace(ctx, nil)
	if err != nil {
		return s.failed(err)
	}
	var t *config.Traced
	for i := range before {
		if before[i].Key() == key {
			t = &before[i]
		}
	}
	if t == nil || t.Kind() != config.List {
		return status.Errorf(codes.InvalidArgument, "settings: %s: no such list", key)
	}
	if why := s.fixed(*t); why != "" {
		return status.Errorf(codes.FailedPrecondition, "settings: %s: %s", key, why)
	}
	old, err := os.ReadFile(s.opts.SavedFile)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return s.failed(err)
	}
	saved, err := tree(old)
	if err != nil {
		return status.Errorf(codes.InvalidArgument, "settings: the saved file does not read: %v", err)
	}
	cur, _ := config.At(saved, strings.Split(key, "."))
	items, _ := cur.([]any)
	next, err := edit(items)
	if err != nil {
		return err
	}
	var data []byte
	if len(next) == 0 {
		data, err = config.Edit(old, nil, []string{key})
	} else {
		data, err = config.Edit(old, map[string]any{key: next}, nil)
	}
	if err != nil {
		return status.Errorf(codes.InvalidArgument, "settings: the saved file does not read: %v", err)
	}
	if data == nil {
		data = []byte{} // nothing left to save; nil would make Trace read the old file
	}
	after, err := s.opts.Trace(ctx, data)
	if err != nil {
		return status.Errorf(codes.InvalidArgument, "settings: %v", err)
	}
	if err := WriteFile(s.opts.SavedFile, data); err != nil {
		return s.failed(err)
	}
	for _, a := range after { // the change applies at once: it does not wait for a restart
		if a.Key() == key {
			s.running[key] = config.Text(a.Value)
		}
	}
	return nil
}

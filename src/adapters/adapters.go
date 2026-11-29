// Package adapters connects a service to the places it keeps data. The core package
// holds what every adapter shares: the Adapter interface, a registry of kinds, named
// instances read from the config, a secret that never sits in a config file, and one
// database/sql wrapper for the SQL adapters. Each kind is a subpackage (postgres,
// clickhouse, duckdb, parquet) that can be used in two ways:
//
// Directly, with its own settings in the service's settings struct:
//
//	type Settings struct {
//	    config.Config `yaml:",inline"`
//	    Postgres postgres.Settings `yaml:"postgres"`
//	}
//	db, err := postgres.Open(ctx, cfg.Postgres)
//
// Or by name, so the config decides which adapters exist. A kind registers itself when
// its package is imported, the way a database/sql driver does:
//
//	import _ "github.com/inorbithr/ahto/src/adapters/postgres"
//
//	type Settings struct {
//	    config.Config `yaml:",inline"`
//	    Adapters adapters.Settings `yaml:"adapters"`
//	}
//	set, err := cfg.Adapters.Open(ctx)
//	db, err := adapters.As[*postgres.DB](set, "main")
//
// A service adds a kind of its own with Register; nothing in this package changes.
package adapters

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"sync"

	"go.yaml.in/yaml/v4"
)

// Adapter is one open connection to a place that holds data.
type Adapter interface {
	// Kind is the name the adapter's kind is registered under, such as "postgres".
	Kind() string
	// Ping reports whether the place can be reached now.
	Ping(ctx context.Context) error
	// Close frees what the adapter holds. The adapter is not used after it.
	Close() error
}

// Options are the settings of one kind. The settings struct of every subpackage
// satisfies it through its pointer.
type Options interface {
	// SetDefaults fills the settings the kind starts from.
	SetDefaults()
	// Validate reports every problem of the settings.
	Validate() error
}

type kind struct {
	fresh func() Options
	open  func(context.Context, Options) (Adapter, error)
}

var (
	mu    sync.RWMutex
	kinds = map[string]kind{}
)

// Register adds a kind: its name in the config and the function that opens it from its
// settings struct S. It is called from the init of the kind's package and panics when
// the name is empty or taken.
func Register[S any, P interface {
	*S
	Options
}, A Adapter](name string, open func(context.Context, S) (A, error)) {
	mu.Lock()
	defer mu.Unlock()
	if name == "" {
		panic("adapters: Register with an empty kind")
	}
	if _, taken := kinds[name]; taken {
		panic("adapters: kind " + name + " is registered twice")
	}
	kinds[name] = kind{
		fresh: func() Options {
			o := P(new(S))
			o.SetDefaults()
			return o
		},
		open: func(ctx context.Context, o Options) (Adapter, error) {
			p, ok := o.(P)
			if !ok {
				return nil, fmt.Errorf("settings of kind %s are %T", name, o)
			}
			a, err := open(ctx, *p)
			if err != nil {
				return nil, err
			}
			return a, nil
		},
	}
}

// Kinds lists the registered kinds in order.
func Kinds() []string {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]string, 0, len(kinds))
	for name := range kinds {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func lookup(name string) (kind, bool) {
	mu.RLock()
	defer mu.RUnlock()
	k, ok := kinds[name]
	return k, ok
}

// Entry is one named adapter of the config: its kind and that kind's settings.
type Entry struct {
	Kind    string
	Options Options
}

// Settings is the "adapters" section of a config: adapters by name.
//
//	adapters:
//	  main:
//	    kind: postgres
//	    database: orders
//	    password: {env: ORDERS_DB_PASSWORD}
//	  events:
//	    kind: clickhouse
//	  lake:
//	    kind: parquet
//	    dir: data/lake
//
// Every key next to "kind" is a setting of that kind, and an unknown key is an error.
// Layers merge by name and by key: a later file may change one setting of "main" and
// leave the rest, and it names the kind again only to add an adapter. Environment
// variables of config.Env do not reach inside this section, because the names are not
// known from the type; a secret is read from the variable or file its setting names.
type Settings struct {
	entries map[string]*Entry
}

// Set adds or replaces the adapter name with the settings of a registered kind, for
// code that builds its settings without a file. Options is a pointer to the settings
// struct of the kind, for example &postgres.Settings{...}.
func (s *Settings) Set(name, kindName string, options Options) error {
	if name == "" {
		return errors.New("an adapter needs a name")
	}
	if _, ok := lookup(kindName); !ok {
		return unknownKind(kindName)
	}
	if s.entries == nil {
		s.entries = map[string]*Entry{}
	}
	s.entries[name] = &Entry{Kind: kindName, Options: options}
	return nil
}

// Names lists the adapters of the settings in order.
func (s Settings) Names() []string {
	out := make([]string, 0, len(s.entries))
	for name := range s.entries {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// Entry returns the adapter name of the settings.
func (s Settings) Entry(name string) (Entry, bool) {
	e, ok := s.entries[name]
	if !ok {
		return Entry{}, false
	}
	return *e, true
}

// SetDefaults does nothing: every entry gets the defaults of its kind when it is read.
// It is here so Settings reads like every other section.
func (s *Settings) SetDefaults() {}

// Validate reports every problem of every adapter, with the adapter's name.
func (s Settings) Validate() error {
	var errs []error
	for _, name := range s.Names() {
		if err := s.entries[name].Options.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("adapters.%s: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

// UnmarshalYAML reads one layer of the section onto what earlier layers set.
func (s *Settings) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode && node.ShortTag() == "!!null" {
		return nil
	}
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: adapters is a mapping of name to settings", node.Line)
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		name, body := node.Content[i].Value, node.Content[i+1]
		if body.Kind != yaml.MappingNode {
			return fmt.Errorf("line %d: adapters.%s is a mapping with a kind", body.Line, name)
		}
		rest := &yaml.Node{Kind: yaml.MappingNode, Tag: body.Tag, Line: body.Line, Column: body.Column}
		kindName := ""
		for j := 0; j+1 < len(body.Content); j += 2 {
			if body.Content[j].Value == "kind" {
				kindName = body.Content[j+1].Value
				continue
			}
			rest.Content = append(rest.Content, body.Content[j], body.Content[j+1])
		}
		entry := s.entries[name]
		switch {
		case entry == nil && kindName == "":
			return fmt.Errorf("line %d: adapters.%s has no kind (registered: %v)", body.Line, name, Kinds())
		case entry == nil || (kindName != "" && kindName != entry.Kind):
			k, ok := lookup(kindName)
			if !ok {
				return fmt.Errorf("line %d: adapters.%s: %w", body.Line, name, unknownKind(kindName))
			}
			entry = &Entry{Kind: kindName, Options: k.fresh()}
		}
		if len(rest.Content) > 0 {
			if err := rest.Load(entry.Options, yaml.WithKnownFields()); err != nil {
				return fmt.Errorf("adapters.%s (%s): %w", name, entry.Kind, err)
			}
		}
		if s.entries == nil {
			s.entries = map[string]*Entry{}
		}
		s.entries[name] = entry
	}
	return nil
}

// MarshalYAML renders the section with the keys UnmarshalYAML reads.
func (s Settings) MarshalYAML() (any, error) {
	out := &yaml.Node{Kind: yaml.MappingNode}
	for _, name := range s.Names() {
		e := s.entries[name]
		body := &yaml.Node{}
		if err := body.Encode(e.Options); err != nil {
			return nil, fmt.Errorf("adapters.%s: %w", name, err)
		}
		if body.Kind != yaml.MappingNode {
			body = &yaml.Node{Kind: yaml.MappingNode}
		}
		body.Content = append([]*yaml.Node{scalar("kind"), scalar(e.Kind)}, body.Content...)
		out.Content = append(out.Content, scalar(name), body)
	}
	return out, nil
}

func scalar(v string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v}
}

func unknownKind(name string) error {
	return fmt.Errorf("no adapter kind %q is registered (registered: %v); import the package of the kind", name, Kinds())
}

// Open opens every adapter of the settings, in the order of their names, and runs
// the pending migrations of each one whose migrations.auto is set. When one fails,
// the ones already open are closed and the error names the adapter.
func (s Settings) Open(ctx context.Context) (*Set, error) {
	set := &Set{items: map[string]Adapter{}, entries: map[string]Entry{}}
	for _, name := range s.Names() {
		e := s.entries[name]
		k, ok := lookup(e.Kind)
		if !ok {
			_ = set.Close()
			return nil, fmt.Errorf("adapters.%s: %w", name, unknownKind(e.Kind))
		}
		a, err := k.open(ctx, e.Options)
		if err != nil {
			_ = set.Close()
			return nil, fmt.Errorf("adapters.%s (%s): %w", name, e.Kind, err)
		}
		set.items[name] = a
		set.entries[name] = *e
		set.order = append(set.order, name)
		if m, ok := e.Options.(Migratable); ok && m.Schema().Migrations.Auto {
			mig, err := set.Migrator(name)
			if err == nil {
				_, err = mig.Up(ctx)
			}
			if err != nil {
				_ = set.Close()
				return nil, fmt.Errorf("adapters.%s (%s) migrations: %w", name, e.Kind, err)
			}
		}
	}
	return set, nil
}

// Set is the open adapters of a Settings, by name.
type Set struct {
	items   map[string]Adapter
	entries map[string]Entry
	order   []string
}

// Migrator returns the migrator of the adapter name. For a kind with no migrations
// it does nothing.
func (s *Set) Migrator(name string) (*Migrator, error) {
	a, ok := s.items[name]
	if !ok {
		return nil, fmt.Errorf("no adapter has the name %q (open: %v)", name, s.order)
	}
	e := s.entries[name]
	return NewMigrator(name, e.Kind, a, e.Options)
}

// Names lists the open adapters in the order they were opened.
func (s *Set) Names() []string { return slices.Clone(s.order) }

// Get returns the adapter name.
func (s *Set) Get(name string) (Adapter, bool) {
	a, ok := s.items[name]
	return a, ok
}

// Ping pings every adapter and reports each one that cannot be reached.
func (s *Set) Ping(ctx context.Context) error {
	var errs []error
	for _, name := range s.order {
		if err := s.items[name].Ping(ctx); err != nil {
			errs = append(errs, fmt.Errorf("adapters.%s: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

// Close closes every adapter, the last opened first.
func (s *Set) Close() error {
	var errs []error
	for _, name := range slices.Backward(s.order) {
		if d, ok := s.items[name].(Database); ok {
			processLocks.forget(d.SQLDB())
		}
		if err := s.items[name].Close(); err != nil {
			errs = append(errs, fmt.Errorf("adapters.%s: %w", name, err))
		}
	}
	s.items, s.entries, s.order = map[string]Adapter{}, map[string]Entry{}, nil
	return errors.Join(errs...)
}

// As returns the adapter name of the set as T: the adapter type of its kind, such as
// *postgres.DB, or an interface it has.
func As[T any](s *Set, name string) (T, error) {
	var zero T
	a, ok := s.Get(name)
	if !ok {
		return zero, fmt.Errorf("no adapter has the name %q (open: %v)", name, s.order)
	}
	t, ok := a.(T)
	if !ok {
		return zero, fmt.Errorf("adapter %q is of kind %s, not %T", name, a.Kind(), zero)
	}
	return t, nil
}

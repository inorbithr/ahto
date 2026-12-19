package config

import (
	"bytes"
	"context"
	"encoding"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"go.yaml.in/yaml/v4"
)

// Layer is one YAML document of settings and the name it is reported under.
// It holds only the keys it wants to set; everything else keeps its value.
type Layer struct {
	Name string
	Data []byte
}

// Request tells a Source what is being loaded.
type Request struct {
	// Env is the selected environment.
	Env Environment
	// Keys is the path of every setting of the type being loaded, for
	// example ["log", "level"].
	Keys [][]string
}

// Source is one place settings come from: a file, a directory, environment
// variables, flags, a secret store. It returns its layers in the order they
// apply.
type Source interface {
	Layers(ctx context.Context, req Request) ([]Layer, error)
}

// Func makes a Source from a function.
type Func func(ctx context.Context, req Request) ([]Layer, error)

// Layers calls f.
func (f Func) Layers(ctx context.Context, req Request) ([]Layer, error) { return f(ctx, req) }

// Load builds the settings of type T for env: T's SetDefaults(Environment) if
// it has one, then each layer in order, then T's ValidateContext(ctx) error, else
// its Validate() error, if it has one.
//
// A key that T does not have is an error, so a misspelt key is not ignored.
// A layer that names an environment in its "env" key is refused when another
// environment is selected.
func Load[T any](ctx context.Context, env Environment, sources ...Source) (T, error) {
	cfg, _, err := load[T](ctx, env, sources)
	return cfg, err
}

// load is Load that also returns the layers it applied, in order.
func load[T any](ctx context.Context, env Environment, sources []Source) (T, []Layer, error) {
	var zero, cfg T
	if d, ok := any(&cfg).(interface{ SetDefaults(Environment) }); ok {
		d.SetDefaults(env)
	}
	req := Request{Env: env, Keys: keys(reflect.TypeFor[T]())}
	var applied []Layer
	for _, s := range sources {
		layers, err := s.Layers(ctx, req)
		if err != nil {
			return zero, nil, fmt.Errorf("config: %w", err)
		}
		for _, l := range layers {
			if err := apply(&cfg, env, l.Data); err != nil {
				return zero, nil, fmt.Errorf("config: %s: %w", l.Name, err)
			}
			applied = append(applied, l)
		}
	}
	// A type that validates with the context (a check that reads host state a print-only
	// command has no need of) does it with ctx, else with Validate.
	var verr error
	switch v := any(&cfg).(type) {
	case interface{ ValidateContext(context.Context) error }:
		verr = v.ValidateContext(ctx)
	case interface{ Validate() error }:
		verr = v.Validate()
	}
	if verr != nil {
		return zero, nil, verr
	}
	return cfg, applied, nil
}

func apply(cfg any, env Environment, data []byte) error {
	var head struct {
		Env *Environment `yaml:"env"`
	}
	loader, err := yaml.NewLoader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	if err := loader.Load(&head); errors.Is(err, io.EOF) {
		return nil // an empty file or only comments: nothing to set
	} else if err != nil {
		return err
	}
	if head.Env != nil && *head.Env != env {
		return fmt.Errorf("is for environment %q, but %q is selected", *head.Env, env)
	}
	return yaml.Load(data, cfg, yaml.WithKnownFields())
}

// LoadDocument decodes the first YAML document in data into v. Data that holds no
// document (empty, blank lines or only comments) leaves v as it is.
func LoadDocument(data []byte, v any) error {
	loader, err := yaml.NewLoader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	if err := loader.Load(v); !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

// Marshal renders settings as YAML, with the same keys the sources use.
func Marshal(cfg any) ([]byte, error) { return yaml.Dump(cfg) }

// EnvironmentFrom reads the environment name from the variable prefix+"ENV".
// It returns Development when the variable is unset or empty. A nil lookup
// means os.LookupEnv.
func EnvironmentFrom(prefix string, lookup func(string) (string, bool)) (Environment, error) {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	if v, ok := lookup(prefix + "ENV"); ok && v != "" {
		return ParseEnvironment(v)
	}
	return Development, nil
}

// File reads one YAML file. JSON is read too, since YAML covers it.
func File(path string) Source {
	return Func(func(context.Context, Request) ([]Layer, error) {
		data, err := os.ReadFile(path) //nolint:gosec // G304: the operator names the config file
		if err != nil {
			return nil, err
		}
		return []Layer{{Name: path, Data: data}}, nil
	})
}

// Dir reads a directory of settings: base.yaml for every environment, then
// <environment>.yaml (for example production.yaml), then local.yaml for one
// machine's own overrides (keep it out of git; it is not read in the test
// environment, so tests give the same result on every machine). A file that
// is absent is skipped; a directory that is absent is an error.
func Dir(dir string) Source {
	return Func(func(_ context.Context, req Request) ([]Layer, error) {
		if info, err := os.Stat(dir); err != nil {
			return nil, err
		} else if !info.IsDir() {
			return nil, fmt.Errorf("%s: not a directory", dir)
		}
		names := []string{"base", string(req.Env)}
		if req.Env != Test {
			names = append(names, "local")
		}
		var layers []Layer
		for _, name := range names {
			path := filepath.Join(dir, name+".yaml")
			data, err := os.ReadFile(path) //nolint:gosec // G304: the operator names the config directory
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			layers = append(layers, Layer{Name: path, Data: data})
		}
		return layers, nil
	})
}

// Path is Dir when path is a directory and File otherwise.
func Path(path string) Source {
	return Func(func(ctx context.Context, req Request) ([]Layer, error) {
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			return Dir(path).Layers(ctx, req)
		}
		return File(path).Layers(ctx, req)
	})
}

// Raw is a value given as text, read the way YAML reads an unquoted value:
// Raw("8080") fills an int or a string, Raw("true") a bool or a string,
// Raw("5s") a time.Duration. Use it in Values for text that comes from an
// environment variable or a similar untyped place.
type Raw string

// MarshalYAML renders r as a plain scalar.
func (r Raw) MarshalYAML() (any, error) {
	return &yaml.Node{Kind: yaml.ScalarNode, Value: string(r)}, nil
}

// Values makes a Source from keys and values, for flags, tests and one-off
// overrides. A key is a path joined with dots: "log.level".
func Values(name string, values map[string]any) Source {
	return Func(func(context.Context, Request) ([]Layer, error) {
		if len(values) == 0 {
			return nil, nil
		}
		tree := map[string]any{}
		for key, v := range values {
			set(tree, strings.Split(key, "."), v)
		}
		data, err := yaml.Dump(tree)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		return []Layer{{Name: name, Data: data}}, nil
	})
}

func set(tree map[string]any, path []string, v any) {
	for _, k := range path[:len(path)-1] {
		next, ok := tree[k].(map[string]any)
		if !ok {
			next = map[string]any{}
			tree[k] = next
		}
		tree = next
	}
	tree[path[len(path)-1]] = v
}

// Env reads one environment variable per setting of the type being loaded:
// the prefix, then the key path in capitals joined with "_". With the prefix
// "AHTO_", log.level is AHTO_LOG_LEVEL and a service's http.addr is
// AHTO_HTTP_ADDR. An unset or empty variable changes nothing. The "env" key is
// left out: the environment is chosen before loading (see EnvironmentFrom).
// A nil lookup means os.LookupEnv.
func Env(prefix string, lookup func(string) (string, bool)) Source {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	return Func(func(ctx context.Context, req Request) ([]Layer, error) {
		values := map[string]any{}
		for _, path := range req.Keys {
			key := strings.Join(path, ".")
			if key == "env" {
				continue
			}
			name := prefix + strings.ToUpper(strings.NewReplacer(".", "_", "-", "_").Replace(key))
			if v, ok := lookup(name); ok && v != "" {
				values[key] = Raw(v)
			}
		}
		return Values("environment "+prefix+"*", values).Layers(ctx, req)
	})
}

var textUnmarshaler = reflect.TypeFor[encoding.TextUnmarshaler]()

// keys lists the path of every setting of t.
func keys(t reflect.Type) [][]string {
	fs := fields(t, nil, 0)
	out := make([][]string, len(fs))
	for i, f := range fs {
		out[i] = f.Path
	}
	return out
}

// fields lists every setting of t, following the yaml tags the decoder follows.
// A map, a list or a type that reads itself from text is one setting.
func fields(t reflect.Type, prefix []string, depth int) []Field {
	leaf := t
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || reflect.PointerTo(t).Implements(textUnmarshaler) || depth > 16 {
		if len(prefix) == 0 {
			return nil
		}
		return []Field{{Path: prefix, Type: leaf}}
	}
	var out []Field
	for f := range t.Fields() {
		if !f.IsExported() {
			continue
		}
		name, opts, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		if name == "-" {
			continue
		}
		path := prefix
		if !strings.Contains(","+opts+",", ",inline,") {
			if name == "" {
				name = strings.ToLower(f.Name)
			}
			path = append(append([]string{}, prefix...), name)
		}
		out = append(out, fields(f.Type, path, depth+1)...)
	}
	return out
}

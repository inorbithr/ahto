package config

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"strings"

	"go.yaml.in/yaml/v4"
)

// Kind is the YAML kind of a setting's value.
type Kind string

// The kinds of a setting.
const (
	Scalar Kind = "scalar"
	List   Kind = "list"
	Map    Kind = "map"
)

// Field is one setting of a settings type: its key path and Go type.
type Field struct {
	Path []string
	Type reflect.Type
}

// Key is the path joined with dots: log.level.
func (f Field) Key() string { return strings.Join(f.Path, ".") }

// Kind says whether the value is a scalar, a list or a map.
func (f Field) Kind() Kind {
	t := f.Type
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Map, reflect.Struct:
		if reflect.PointerTo(t).Implements(textUnmarshaler) {
			return Scalar
		}
		return Map
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 {
			return Scalar
		}
		return List
	default:
		return Scalar
	}
}

// Plain reports whether the value is a scalar or a list of scalars: something a
// person can write on one line.
func (f Field) Plain() bool {
	switch f.Kind() {
	case Scalar:
		return true
	case List:
		e := f.Type
		for e.Kind() == reflect.Pointer {
			e = e.Elem()
		}
		return Field{Type: e.Elem()}.Kind() == Scalar
	default:
		return false
	}
}

// Fields lists every setting of T, as Load reads them.
func Fields[T any]() []Field { return fields(reflect.TypeFor[T](), nil, 0) }

// Traced is one setting after a load: the value in effect, the default of the
// environment and the last layer that set it.
type Traced struct {
	Field
	// Value and Default are the values as YAML decodes them into an untyped
	// value: a string, a number, a bool, a list or a map. Use Text to print them.
	Value, Default any
	// Layer is the name of the last layer that set the key; empty when the
	// default applies.
	Layer string
}

// Trace loads T as Load does and also reports, for every setting, its value,
// its default and the last layer that set it.
func Trace[T any](ctx context.Context, env Environment, sources ...Source) (T, []Traced, error) {
	var zero, def T
	if d, ok := any(&def).(interface{ SetDefaults(Environment) }); ok {
		d.SetDefaults(env)
	}
	cfg, layers, err := load[T](ctx, env, sources)
	if err != nil {
		return zero, nil, err
	}
	now, err := tree(cfg)
	if err != nil {
		return zero, nil, err
	}
	base, err := tree(def)
	if err != nil {
		return zero, nil, err
	}
	trees := make([]map[string]any, len(layers))
	for i, l := range layers {
		if err := yaml.Load(l.Data, &trees[i]); err != nil {
			return zero, nil, fmt.Errorf("config: %s: %w", l.Name, err)
		}
	}
	all := Fields[T]()
	out := make([]Traced, 0, len(all))
	for _, f := range all {
		t := Traced{Field: f}
		t.Value, _ = At(now, f.Path)
		t.Default, _ = At(base, f.Path)
		for i, l := range layers {
			if _, ok := At(trees[i], f.Path); ok {
				t.Layer = l.Name
			}
		}
		out = append(out, t)
	}
	return cfg, out, nil
}

// tree renders v as YAML and reads it back as nested maps.
func tree(v any) (map[string]any, error) {
	data, err := yaml.Dump(v)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	return m, yaml.Load(data, &m)
}

// At finds the value at path in a tree of nested maps, as YAML decodes a document.
func At(m map[string]any, path []string) (any, bool) {
	var v any = m
	for _, k := range path {
		mm, ok := v.(map[string]any)
		if !ok {
			return nil, false
		}
		if v, ok = mm[k]; !ok {
			return nil, false
		}
	}
	return v, true
}

// Text prints a value as one line of YAML: 127.0.0.1:8080, true, 5m0s, [a, b].
func Text(v any) string {
	var n yaml.Node
	if err := n.Encode(v); err != nil {
		return fmt.Sprint(v)
	}
	if n.Kind == yaml.SequenceNode || n.Kind == yaml.MappingNode {
		n.Style = yaml.FlowStyle
	}
	data, err := yaml.Dump(&n)
	if err != nil {
		return fmt.Sprint(v)
	}
	return strings.TrimSpace(string(data))
}

// TextSource is a layer given as YAML text, for example settings that are about to be
// saved and must be checked first.
func TextSource(name string, data []byte) Source {
	return Func(func(context.Context, Request) ([]Layer, error) {
		if len(data) == 0 {
			return nil, nil
		}
		return []Layer{{Name: name, Data: data}}, nil
	})
}

// Optional reads one YAML file like File, and nothing when the file is absent.
func Optional(path string) Source {
	return Func(func(context.Context, Request) ([]Layer, error) {
		if path == "" {
			return nil, nil
		}
		data, err := os.ReadFile(path) //nolint:gosec // G304: the saved settings file of this program
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return []Layer{{Name: path, Data: data}}, nil
	})
}

// Edit changes the YAML document data: each key of values (a dotted path) gets
// the value, and each key of reset is taken out, with the maps left empty by it.
// Values are untyped, as YAML decodes them. It returns the new document.
func Edit(data []byte, values map[string]any, reset []string) ([]byte, error) {
	m := map[string]any{}
	if len(data) > 0 {
		if err := yaml.Load(data, &m); err != nil {
			return nil, err
		}
		if m == nil {
			m = map[string]any{}
		}
	}
	for key, v := range values {
		set(m, strings.Split(key, "."), v)
	}
	for _, key := range reset {
		unset(m, strings.Split(key, "."))
	}
	if len(m) == 0 {
		return nil, nil
	}
	return yaml.Dump(m)
}

func unset(m map[string]any, path []string) {
	if len(path) == 1 {
		delete(m, path[0])
		return
	}
	next, ok := m[path[0]].(map[string]any)
	if !ok {
		return
	}
	unset(next, path[1:])
	if len(next) == 0 {
		delete(m, path[0])
	}
}

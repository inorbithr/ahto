package config

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
)

// Source is one place settings come from. Apply changes only the fields the
// source has a value for and leaves the rest as it found them.
type Source interface {
	Name() string
	Apply(ctx context.Context, cfg *Config) error
}

// Load builds the Config for env: defaults, then each source in order, then
// validation. A source may not change the environment: a file written for one
// environment is refused in another.
func Load(ctx context.Context, env Environment, sources ...Source) (Config, error) {
	cfg := Default(env)
	for _, s := range sources {
		if err := s.Apply(ctx, &cfg); err != nil {
			return Config{}, fmt.Errorf("config: source %s: %w", s.Name(), err)
		}
		if cfg.Env != env {
			return Config{}, fmt.Errorf("config: source %s is for environment %q, but %q is selected", s.Name(), cfg.Env, env)
		}
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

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

type sourceFunc struct {
	name  string
	apply func(context.Context, *Config) error
}

func (s sourceFunc) Name() string                                 { return s.name }
func (s sourceFunc) Apply(ctx context.Context, cfg *Config) error { return s.apply(ctx, cfg) }

// Func makes a Source from a function, for flags, tests and one-off overrides.
func Func(name string, apply func(context.Context, *Config) error) Source {
	return sourceFunc{name: name, apply: apply}
}

// File reads a JSON file shaped like Config. Fields the file leaves out keep
// their value. An unknown field is an error, so a misspelt key is not ignored.
func File(path string) Source {
	return Func("file "+path, func(_ context.Context, cfg *Config) error {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		return dec.Decode(cfg)
	})
}

// Env reads environment variables named prefix+KEY, for example with the
// prefix "AHTO_": AHTO_LOG_LEVEL and AHTO_LOG_FORMAT. An unset or empty
// variable changes nothing. A nil lookup means os.LookupEnv.
func Env(prefix string, lookup func(string) (string, bool)) Source {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	return Func("environment "+prefix+"*", func(_ context.Context, cfg *Config) error {
		for key, dst := range map[string]*string{
			"LOG_LEVEL":  &cfg.Log.Level,
			"LOG_FORMAT": &cfg.Log.Format,
		} {
			if v, ok := lookup(prefix + key); ok && v != "" {
				*dst = v
			}
		}
		return nil
	})
}

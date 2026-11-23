// Package config holds settings and loads them from layered YAML sources.
//
// Load builds a settings value in a fixed order: the defaults of the chosen
// Environment, then every Layer of every Source in the order given, then
// Validate. A later layer wins over an earlier one, key by key.
//
// Config is the base every program shares. A service extends it by embedding
// it inline and adding its own sections:
//
//	type Settings struct {
//		config.Config `yaml:",inline"`
//		HTTP          HTTP `yaml:"http"`
//	}
//
//	cfg, err := config.Load[Settings](ctx, env,
//		config.Dir("configs"),            // base.yaml, <env>.yaml, local.yaml
//		config.Dir("services/a/configs"), // the same three names, service A only
//		config.Env("AHTO_", nil),         // AHTO_HTTP_ADDR, AHTO_LOG_LEVEL, ...
//	)
//
// The service gives its own defaults and rules by declaring SetDefaults and
// Validate on its type and calling the embedded Config's methods first.
//
// Secrets do not belong in config files: read them from the environment or a
// secret store through a Source.
package config

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Environment names where the program runs. It selects the defaults.
type Environment string

const (
	Development Environment = "development"
	Test        Environment = "test"
	Staging     Environment = "staging"
	Production  Environment = "production"
)

// Environments lists every known environment.
func Environments() []Environment {
	return []Environment{Development, Test, Staging, Production}
}

// ParseEnvironment reads an environment name. It ignores case and outer
// spaces and accepts the short forms "dev" and "prod".
func ParseEnvironment(s string) (Environment, error) {
	switch v := strings.ToLower(strings.TrimSpace(s)); v {
	case "dev":
		return Development, nil
	case "prod":
		return Production, nil
	default:
		if e := Environment(v); slices.Contains(Environments(), e) {
			return e, nil
		}
		return "", fmt.Errorf("config: unknown environment %q (want one of %v)", s, Environments())
	}
}

// IsProduction reports whether e is the production environment.
func (e Environment) IsProduction() bool { return e == Production }

// Config is the base set of settings every program shares. Add a shared
// section as a new field with its defaults in SetDefaults and its rules in
// Validate. A service adds its own sections by embedding Config inline.
type Config struct {
	Env Environment `yaml:"env"`
	Log Log         `yaml:"log"`
}

// Base returns the base settings. A type that embeds Config gets this method
// too, which is how shared code (the command line, the logger setup) reaches
// the base sections of any service's settings.
func (c *Config) Base() *Config { return c }

// Log configures the logger.
type Log struct {
	// Level is one of LogLevels.
	Level string `yaml:"level"`
	// Format is one of LogFormats.
	Format string `yaml:"format"`
}

// LogLevels and LogFormats are the accepted values of the Log section.
var (
	LogLevels  = []string{"trace", "debug", "info", "warn", "error", "fatal", "panic", "disabled"}
	LogFormats = []string{"console", "json"}
)

// SetDefaults fills c with the settings env starts from. Load calls it before
// any source is read.
func (c *Config) SetDefaults(env Environment) {
	c.Env = env
	c.Log = Log{Level: "info", Format: "json"}
	switch env {
	case Development:
		c.Log = Log{Level: "debug", Format: "console"}
	case Test:
		c.Log = Log{Level: "warn", Format: "console"}
	}
}

// Default returns the base settings an environment starts from.
func Default(env Environment) Config {
	var cfg Config
	cfg.SetDefaults(env)
	return cfg
}

// Validate reports every invalid setting at once.
func (c Config) Validate() error {
	var errs []error
	if !slices.Contains(Environments(), c.Env) {
		errs = append(errs, fmt.Errorf("env: unknown environment %q", c.Env))
	}
	if !slices.Contains(LogLevels, c.Log.Level) {
		errs = append(errs, fmt.Errorf("log.level: %q is not one of %v", c.Log.Level, LogLevels))
	}
	if !slices.Contains(LogFormats, c.Log.Format) {
		errs = append(errs, fmt.Errorf("log.format: %q is not one of %v", c.Log.Format, LogFormats))
	}
	if len(errs) == 0 {
		return nil
	}
	return fmt.Errorf("config: invalid: %w", errors.Join(errs...))
}

type contextKey[T any] struct{}

// WithContext returns a context that carries cfg. Each settings type has its
// own slot, so a service's settings and the base Config can both be stored.
func WithContext[T any](ctx context.Context, cfg T) context.Context {
	return context.WithValue(ctx, contextKey[T]{}, cfg)
}

// FromContext returns the settings of type T stored by WithContext.
func FromContext[T any](ctx context.Context) (T, bool) {
	cfg, ok := ctx.Value(contextKey[T]{}).(T)
	return cfg, ok
}

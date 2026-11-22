// Package config holds ahto's settings and loads them from layered sources.
//
// A Config is a plain value. Load builds it in a fixed order: the defaults of
// the chosen Environment, then each Source in the order given, then Validate.
// A later source wins over an earlier one. New places to read settings from
// (a secret store, a remote service) are added by implementing Source; the
// rest of the program only ever sees the finished Config.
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

// Config is the full set of settings. Add a section as a new struct field
// with its defaults in Default and its rules in Validate.
type Config struct {
	Env Environment `json:"env"`
	Log Log         `json:"log"`
}

// Log configures the logger.
type Log struct {
	// Level is one of LogLevels.
	Level string `json:"level"`
	// Format is one of LogFormats.
	Format string `json:"format"`
}

// LogLevels and LogFormats are the accepted values of the Log section.
var (
	LogLevels  = []string{"trace", "debug", "info", "warn", "error", "fatal", "panic", "disabled"}
	LogFormats = []string{"console", "json"}
)

// Default returns the settings an environment starts from.
func Default(env Environment) Config {
	cfg := Config{Env: env, Log: Log{Level: "info", Format: "json"}}
	switch env {
	case Development:
		cfg.Log = Log{Level: "debug", Format: "console"}
	case Test:
		cfg.Log = Log{Level: "warn", Format: "console"}
	}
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

type contextKey struct{}

// WithContext returns a context that carries cfg.
func WithContext(ctx context.Context, cfg Config) context.Context {
	return context.WithValue(ctx, contextKey{}, cfg)
}

// FromContext returns the Config stored by WithContext.
func FromContext(ctx context.Context) (Config, bool) {
	cfg, ok := ctx.Value(contextKey{}).(Config)
	return cfg, ok
}

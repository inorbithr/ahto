// Package logger sets up zerolog for ahto.
//
// Call Setup once at start. After that, code logs through the global logger
// of github.com/rs/zerolog/log (log.Info().Msg("...")) or through
// zerolog.Ctx(ctx). New builds a logger without touching any global, for
// tests and for components that want their own.
package logger

import (
	"fmt"
	"io"
	"os"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// Formats accepted in Options.Format.
const (
	FormatJSON    = "json"
	FormatConsole = "console"
)

// Options configures a logger. The zero value logs JSON at info to stderr.
type Options struct {
	// Level is a zerolog level name: trace, debug, info, warn, error, fatal,
	// panic or disabled. Empty means info.
	Level string
	// Format is FormatJSON or FormatConsole. Empty means FormatJSON.
	Format string
	// Output is where log lines go. Nil means os.Stderr.
	Output io.Writer
}

// New builds a logger from o. It changes no global state.
func New(o Options) (zerolog.Logger, error) {
	level := zerolog.InfoLevel
	if o.Level != "" {
		var err error
		if level, err = zerolog.ParseLevel(o.Level); err != nil || level == zerolog.NoLevel {
			return zerolog.Nop(), fmt.Errorf("logger: unknown level %q", o.Level)
		}
	}
	out := o.Output
	if out == nil {
		out = os.Stderr
	}
	switch o.Format {
	case "", FormatJSON:
	case FormatConsole:
		out = zerolog.ConsoleWriter{Out: out, TimeFormat: time.RFC3339, NoColor: !isTerminal(out)}
	default:
		return zerolog.Nop(), fmt.Errorf("logger: unknown format %q", o.Format)
	}
	return zerolog.New(out).Level(level).With().Timestamp().Logger(), nil
}

// Setup builds a logger from o and installs it as the global logger of
// github.com/rs/zerolog/log and as the default for zerolog.Ctx. Call it once,
// before other goroutines log.
func Setup(o Options) error {
	l, err := New(o)
	if err != nil {
		return err
	}
	log.Logger = l
	zerolog.DefaultContextLogger = &l
	return nil
}

// isTerminal reports whether w is a terminal that should get colours.
// NO_COLOR (https://no-color.org) turns colours off.
func isTerminal(w io.Writer) bool {
	return os.Getenv("NO_COLOR") == "" && Terminal(w) != nil
}

// Terminal returns the terminal w writes to, or nil when it is not one. A writer that
// wraps another (Unwrap() io.Writer) is looked through.
func Terminal(w io.Writer) *os.File {
	for {
		u, ok := w.(interface{ Unwrap() io.Writer })
		if !ok {
			break
		}
		w = u.Unwrap()
	}
	f, ok := w.(*os.File)
	if !ok {
		return nil
	}
	info, err := f.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return nil
	}
	return f
}

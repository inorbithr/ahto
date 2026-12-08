package debug

import (
	"errors"
	"fmt"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/internal/datadir"
)

// DefaultListen is where `ahto serve` takes OTLP/HTTP by default: the port OpenTelemetry
// exporters send to when nothing else is set, on loopback only.
const DefaultListen = "127.0.0.1:4318"

// Settings say where the debug store is and how long it keeps what it got.
type Settings struct {
	// Path is the DuckDB file of the store, beside the lake and not in it: telemetry is not
	// history. One process at a time opens it, `ahto serve`. The default is
	// debug/debug.duckdb in ahto's data folder ($XDG_DATA_HOME/ahto, or
	// ~/.local/share/ahto).
	Path string `yaml:"path"`
	// Limits cap the store's DuckDB threads and memory. The node sets them at open time from
	// lake.Limits.StoreEngine; they are not a setting.
	Limits duckdb.StoreLimits `yaml:"-"`
	// RetentionDays is how many days the store keeps spans, logs, builds and crashes,
	// counted from when ahto received them: 7 by default, 1 to 90.
	RetentionDays int `yaml:"retention_days"`
	// Ingest is the optional remote write-only intake (ingest.go). Off by default.
	Ingest Ingest `yaml:"ingest"`
}

// SetDefaults fills the default path and retention.
func (s *Settings) SetDefaults() {
	s.Path = datadir.Join("debug", "debug.duckdb")
	s.RetentionDays = 7
}

// Validate reports every problem of the settings.
func (s Settings) Validate() error {
	var errs []error
	if s.Path == "" {
		errs = append(errs, errors.New("debug.path is empty and there is no home folder to default to"))
	}
	if s.RetentionDays < 1 || s.RetentionDays > 90 {
		errs = append(errs, fmt.Errorf("debug.retention_days %d is not 1 to 90", s.RetentionDays))
	}
	if err := s.Ingest.validate(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

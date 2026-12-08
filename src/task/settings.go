package task

import (
	"errors"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/internal/datadir"
)

// Settings say where the node's task store is.
type Settings struct {
	// Path is the DuckDB file of the store. One process at a time opens it, read-write:
	// `ahto serve`, or `ahto task` while no gateway holds it. The default is
	// tasks/tasks.duckdb in ahto's data folder ($XDG_DATA_HOME/ahto, or
	// ~/.local/share/ahto).
	Path string `yaml:"path"`
	// Limits cap the store's DuckDB threads and memory. The node sets them at open time from
	// lake.Limits.StoreEngine; they are not a setting.
	Limits duckdb.StoreLimits `yaml:"-"`
}

// SetDefaults fills the default path.
func (s *Settings) SetDefaults() { s.Path = datadir.Join("tasks", "tasks.duckdb") }

// Validate reports every problem of the settings.
func (s Settings) Validate() error {
	if s.Path == "" {
		return errors.New("tasks.path is empty and there is no home folder to default to")
	}
	return nil
}

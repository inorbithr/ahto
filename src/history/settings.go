// Package history keeps, on this machine, what the owner's agent programs sent and got back
// (atlas/rfc/0053-inspector-history-kept-locally-in-one-store.md, "the first slice"): events
// with the bodies split into parts, each part kept once for its owner, in one private DuckDB
// file, until history.keep_days or history.max_bytes takes the oldest.
package history

import (
	"errors"
	"fmt"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/internal/datadir"
	"github.com/inorbithr/ahto/src/protocol"
)

// Settings say whether history is kept, where, and for how long.
type Settings struct {
	// Enabled keeps history. Off by default: nothing is opened and nothing is written.
	Enabled bool `yaml:"enabled"`
	// Path is the DuckDB file of the store. The default is history/history.duckdb in ahto's
	// data folder ($XDG_DATA_HOME/ahto, or ~/.local/share/ahto).
	Path string `yaml:"path"`
	// KeepDays is how many finished days stay besides today; older ones are removed. 0 keeps
	// with no end by age. Default DefaultKeepDays.
	KeepDays int `yaml:"keep_days"`
	// MaxBytes is the most one owner's history holds, counted as the rows and the compressed
	// parts; past it the oldest go first. 0 keeps with no end by size. Default
	// DefaultMaxBytes.
	MaxBytes int64 `yaml:"max_bytes"`
	// ContainerPeer is the one address the published port of a container arrives from, when
	// the gateway runs in a container and the history is for the machine that runs it
	// (protocol.ParsePublishedPeers). Default none.
	ContainerPeer protocol.AddressList `yaml:"container_peer"`
	// Limits cap the store's DuckDB threads and memory; the node sets them at open time.
	Limits duckdb.StoreLimits `yaml:"-"`
}

// The defaults of Settings.
const (
	DefaultKeepDays = 30
	DefaultMaxBytes = 2 << 30
)

// SetDefaults fills the default path and ends.
func (s *Settings) SetDefaults() {
	s.Path = datadir.Join("history", "history.duckdb")
	s.KeepDays, s.MaxBytes = DefaultKeepDays, DefaultMaxBytes
}

// Validate reports every problem of the settings.
func (s Settings) Validate() error {
	var errs []error
	if s.Enabled && s.Path == "" {
		errs = append(errs, errors.New("history.path is empty and there is no home folder to default to"))
	}
	if s.KeepDays < 0 || s.MaxBytes < 0 {
		errs = append(errs, errors.New("history.keep_days and history.max_bytes are 0 or more"))
	}
	if _, err := protocol.ParsePublishedPeers("history.container_peer", s.ContainerPeer); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// Outside refuses a Path inside dir, the folder of the setting key, which ahto lets its
// users read (lake.dir).
func (s Settings) Outside(key, dir string) error {
	if s.Enabled && datadir.Within(s.Path, dir) {
		return fmt.Errorf("history.path %s is inside %s %s, which ahto lets its users read; move it out", s.Path, key, dir)
	}
	return nil
}

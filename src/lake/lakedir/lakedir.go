// Package lakedir holds the names of a lake's directory that a program needs without
// opening the lake: where the default lake is, the LAKE marker, the current manifest's
// pointer and the cache folder. It imports only the standard library, so the small `ahto`
// front binary finds a lake with the same code as package lake (atlas/studies/0008).
package lakedir

import (
	"fmt"
	"os"
	"path/filepath"
)

// Names relative to the lake directory (atlas/rfc/0004, Storage layout).
const (
	// Marker is the LAKE file: {"lake_id": ..., "format": ...}.
	Marker = "LAKE"
	// Current names the published manifest, as ManifestName and a newline.
	Current = "manifest/current"
	// Cache holds files any ahto may rebuild from the lake, such as listings of trees.
	// Recovery does not look in it.
	Cache = "cache"
)

// Default is the lake directory when the config names none: $XDG_DATA_HOME/ahto/lake,
// else $HOME/.local/share/ahto/lake; "" when neither is set.
func Default() string {
	if d := os.Getenv("XDG_DATA_HOME"); d != "" && filepath.IsAbs(d) {
		return filepath.Join(d, "ahto", "lake")
	}
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		return filepath.Join(h, ".local", "share", "ahto", "lake")
	}
	return ""
}

// ManifestName is the file name of the manifest with sequence number seq.
func ManifestName(seq int64) string { return fmt.Sprintf("m-%08d.json", seq) }

// Package datadir is where ahto keeps its data when the config names no place:
// $XDG_DATA_HOME/ahto, else $HOME/.local/share/ahto. The lake, the p2p keys and the task
// store each take a folder in it. It imports only the standard library, so the small
// `ahto` front binary may use it (see package lakedir).
package datadir

import (
	"os"
	"path/filepath"
)

// Join is elem below the data folder, for example Join("lake"); "" when neither
// XDG_DATA_HOME (absolute) nor HOME is set.
func Join(elem ...string) string {
	base := ""
	if d := os.Getenv("XDG_DATA_HOME"); d != "" && filepath.IsAbs(d) {
		base = filepath.Join(d, "ahto")
	} else if h, err := os.UserHomeDir(); err == nil && h != "" {
		base = filepath.Join(h, ".local", "share", "ahto")
	}
	if base == "" {
		return ""
	}
	return filepath.Join(append([]string{base}, elem...)...)
}

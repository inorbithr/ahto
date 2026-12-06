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
	return below("XDG_DATA_HOME", filepath.Join(".local", "share"), elem)
}

// State is elem below the state folder, for logs and pid files: $XDG_STATE_HOME/ahto,
// else $HOME/.local/state/ahto; "" when neither XDG_STATE_HOME (absolute) nor HOME is set.
func State(elem ...string) string {
	return below("XDG_STATE_HOME", filepath.Join(".local", "state"), elem)
}

func below(env, homeRel string, elem []string) string {
	base := ""
	if d := os.Getenv(env); d != "" && filepath.IsAbs(d) {
		base = filepath.Join(d, "ahto")
	} else if h, err := os.UserHomeDir(); err == nil && h != "" {
		base = filepath.Join(h, homeRel, "ahto")
	}
	if base == "" {
		return ""
	}
	return filepath.Join(append([]string{base}, elem...)...)
}

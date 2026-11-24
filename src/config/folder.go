package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// LocalFolder is a folder a client named on the server's machine, as the server reads it:
// "file://" is dropped, "~/" is the home directory, and a relative path is refused
// because the server's working directory means nothing to the caller. Adding a
// repository and adding a function both take folders this way.
func LocalFolder(raw string) (string, error) {
	p := strings.TrimPrefix(raw, "file://")
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("no home directory for ~/: %w", err)
		}
		p = filepath.Join(home, rest)
	}
	if !filepath.IsAbs(p) {
		return "", errors.New("give the folder as an absolute path or one starting with ~/")
	}
	return p, nil
}

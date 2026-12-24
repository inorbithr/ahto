//go:build !unix

package cli

import "os"

// hardLinks is 1: this system does not say, and no sandbox provider is meant for it.
func hardLinks(os.FileInfo) uint64 { return 1 }

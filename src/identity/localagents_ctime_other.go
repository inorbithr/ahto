//go:build !linux && !darwin && !freebsd

package identity

import "io/fs"

// changed is unknown here: the key then rests on the inode, size and modification time.
func changed(fs.FileInfo) int64 { return 0 }

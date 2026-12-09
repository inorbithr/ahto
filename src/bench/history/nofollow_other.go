//go:build !unix

package history

import "io/fs"

// Without O_NOFOLLOW the Lstat of every component in writeUnder is the whole guard.
const noFollow = 0

func hardLinked(fs.FileInfo) bool { return false }

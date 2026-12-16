//go:build !unix

package history

import "os"

// ownedByRoot is false where there is no uid: a local sandbox run needs Linux anyway.
func ownedByRoot(os.FileInfo) bool { return false }

//go:build !unix

package identity

import "io/fs"

// ownedByUs: the mode bits say nothing about the owner here, so the folder's own protection holds.
func ownedByUs(fs.FileInfo) bool { return true }

// fileID is unknown here.
func fileID(fs.FileInfo) (ino, dev uint64) { return 0, 0 }

// ownerCheckKnown says whether ownedByUs reads the owner here.
const ownerCheckKnown = false

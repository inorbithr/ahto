//go:build !unix

package datadir

import "io/fs"

const modesHold = false

func ownedByMe(fs.FileInfo) bool { return true }

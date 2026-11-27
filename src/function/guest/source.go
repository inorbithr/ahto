//go:build !wasip1

package guest

import "embed"

// Source is this package's own source, which `ahto function new` copies into a new
// function's folder so the function builds without the ahto module. It is not in a module.
//
//go:embed guest.go codec.go abi_wasip1.go
var Source embed.FS

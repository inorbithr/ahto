//go:build !darwin

package sandbox

import (
	"context"
	"runtime"
)

// NewSeatbelt answers the refusal: Seatbelt is part of macOS.
func NewSeatbelt(context.Context, string) (Confiner, error) {
	return nil, Refuse(ReasonNoProvider, "no sandbox provider is built into this version of ahto for %s", runtime.GOOS)
}

//go:build !unix

package history

// A fix run is refused off Linux (ErrLinuxOnly): there is nothing to scrub.
var scrubSelf = func([]Task) error { return nil }

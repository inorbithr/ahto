// Package diskfree says how much room a filesystem has. It is the one place that asks the
// system (src/nodestats and `ahto bundle fetch` both use it).
package diskfree

// Usage is the size of the filesystem that holds dir and the space free to an unprivileged
// user. ok is false when the system does not say; a caller then goes on without the check.
func Usage(dir string) (total, free uint64, ok bool) { return usage(dir) }

// Free is the bytes free to an unprivileged user on the filesystem that holds dir; ok is
// false when the system does not say. Its signature is what the callers that take a fake
// for their tests (the bundle fetcher, the parse stage) ask for.
func Free(dir string) (free uint64, ok bool) {
	_, free, ok = usage(dir)
	return free, ok
}

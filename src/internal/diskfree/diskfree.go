// Package diskfree says how much room a filesystem has. It is the one place that asks the
// system (src/nodestats and `ahto bundle fetch` both use it).
package diskfree

// Usage is the size of the filesystem that holds dir and the space free to an unprivileged
// user. ok is false when the system does not say; a caller then goes on without the check.
func Usage(dir string) (total, free uint64, ok bool) { return usage(dir) }

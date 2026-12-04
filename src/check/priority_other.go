//go:build !darwin

package check

// lowerPriority does nothing here: on Linux a nice value set from Go applies to one thread,
// not to the checks the process starts. See priority_darwin.go.
func lowerPriority() {}

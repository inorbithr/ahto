package check

import "syscall"

// lowerPriority sets this process to nice 10, so the checks it starts (they inherit it)
// give way to the desktop and to other work. On macOS the value is per process; on Linux
// it would be per thread, so the other systems leave it alone (priority_other.go).
func lowerPriority() { _ = syscall.Setpriority(syscall.PRIO_PROCESS, 0, 10) }

// Package procgroup starts a command in a process group of its own and signals the whole
// group, so the helpers a command started end with it. It is Unix only; on other systems
// Kill is a no-op there.
package procgroup

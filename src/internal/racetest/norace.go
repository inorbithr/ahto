//go:build !race

// Package racetest says whether the race detector is on: it allocates, so tests that
// count allocations skip under it.
package racetest

// Enabled is true when the race detector runs.
const Enabled = false

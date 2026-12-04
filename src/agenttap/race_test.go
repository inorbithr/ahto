//go:build race

package agenttap

// raceEnabled is set when the race detector runs; it allocates, so allocation tests skip.
const raceEnabled = true

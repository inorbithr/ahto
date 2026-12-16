//go:build race

package picture

// raceOn: the race detector makes sync.Pool drop items at random, so an allocation count is not stable.
const raceOn = true

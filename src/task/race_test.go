//go:build race

package task

// raceDetector is true when the tests run with -race, which makes DuckDB calls many times
// slower, so timing targets are logged instead of checked.
const raceDetector = true

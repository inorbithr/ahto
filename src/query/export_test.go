package query

import (
	"maps"
	"slices"
)

// Views are the names client SQL reads as tables, sorted.
func Views(e *Engine) []string { return slices.Sorted(maps.Keys(e.views)) }

package sdk

import "testing"

// A typed capture copies values into a fixed buffer, so no argument escapes.
type slot struct {
	site int
	ints [4]int64
	str  [256]byte // strings cut at 256 B (study 0028)
	strN int
}

var tring [256]slot

//go:noinline
func captureTyped(site int, a, b, c int64, s string) {
	n := pos.Add(1) & 255
	t := &tring[n]
	t.site, t.ints[0], t.ints[1], t.ints[2] = site, a, b, c
	t.strN = copy(t.str[:], s)
}

//go:noinline
func probedTyped(i int, o *order) int {
	if sites[11].Load() != 0 {
		captureTyped(11, int64(i), 0, 0, "")
	}
	total := i * 3
	if sites[12].Load() != 0 {
		captureTyped(12, int64(i), int64(total), 0, "")
	}
	for _, it := range o.Items {
		if sites[13].Load() != 0 {
			captureTyped(13, int64(i), int64(total), int64(it), "")
		}
		total += it
	}
	if sites[14].Load() != 0 {
		captureTyped(14, int64(i), int64(total), 0, "")
	}
	label := o.Name + "!"
	if sites[15].Load() != 0 {
		captureTyped(15, int64(i), int64(total), int64(o.ID), label)
	}
	total += len(label)
	return total
}

func BenchmarkTypedOff(b *testing.B) { bench(b, probedTyped) }
func BenchmarkTypedOnLine(b *testing.B) {
	sites[15].Store(1)
	defer sites[15].Store(0)
	bench(b, probedTyped)
}

package monitor

import (
	"slices"
	"time"
)

// Window is the uptime over one span.
type Window struct {
	Seconds, Runs, Passes uint32
	P50, P95              uint32
}

// Bucket is the runs of one slice of time.
type Bucket struct {
	Start         time.Time
	Runs, Passes  uint32
	P50, P95      uint32
	FailuresClass map[uint8]uint32
}

// percentile of a sorted slice, 0 for none.
func percentile(sorted []uint16, p int) uint32 {
	if len(sorted) == 0 {
		return 0
	}
	return uint32(sorted[(len(sorted)-1)*p/100])
}

// windows sums samples (oldest first) over each span ending at now. Computed on read by
// walking the ring: nothing is precomputed.
func windows(ss []Sample, now time.Time, spans []time.Duration) []Window {
	out := make([]Window, len(spans))
	lat := make([][]uint16, len(spans))
	for i, sp := range spans {
		out[i].Seconds = uint32(sp / time.Second)
	}
	for _, s := range ss {
		age := now.Unix() - int64(s.At)
		for i, sp := range spans {
			if age <= int64(sp/time.Second) {
				out[i].Runs++
				if s.OK() {
					out[i].Passes++
				}
				lat[i] = append(lat[i], s.LatencyMS)
			}
		}
	}
	for i := range out {
		slices.Sort(lat[i])
		out[i].P50, out[i].P95 = percentile(lat[i], 50), percentile(lat[i], 95)
	}
	return out
}

// series buckets the samples of the last window seconds into n equal buckets, the last one with now in it.
func series(ss []Sample, now time.Time, window, n int) ([]Bucket, int) {
	width := max(window/n, 1)
	n = (window + width - 1) / width
	end := now.Unix() + 1 // the second it is counts, so a check just made is in the last bucket
	start := end - int64(n*width)
	out := make([]Bucket, n)
	lat := make([][]uint16, n)
	for i := range out {
		out[i].Start = time.Unix(start+int64(i*width), 0)
	}
	for _, s := range ss {
		i := (int64(s.At) - start) / int64(width)
		if int64(s.At) < start || i >= int64(n) {
			continue
		}
		b := &out[i]
		b.Runs++
		lat[i] = append(lat[i], s.LatencyMS)
		if s.OK() {
			b.Passes++
			continue
		}
		if b.FailuresClass == nil {
			b.FailuresClass = map[uint8]uint32{}
		}
		b.FailuresClass[s.ErrClass()]++
	}
	for i := range out {
		slices.Sort(lat[i])
		out[i].P50, out[i].P95 = percentile(lat[i], 50), percentile(lat[i], 95)
	}
	return out, width
}

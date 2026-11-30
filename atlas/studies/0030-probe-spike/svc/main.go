// svc is the probe spike's test service: one goroutine calls work as fast as it can and
// times each call; another ticks every millisecond and records how late each tick is,
// which shows a pause of the whole process. Every second it prints one line of stats.
package main

import (
	"flag"
	"fmt"
	"os"
	"sort"
	"sync/atomic"
	"time"
)

type order struct {
	ID    int
	Name  string
	Items []int
}

//go:noinline
func work(i int, o *order) int {
	total := i * 3
	for _, it := range o.Items {
		total += it
	}
	label := o.Name + "!"
	total += len(label) // probe line: total, label, i, o are in scope
	return total
}

var sink int64
var lateMax atomic.Int64

func main() {
	secs := flag.Int("secs", 20, "how long to run")
	flag.Parse()
	fmt.Fprintf(os.Stderr, "pid %d\n", os.Getpid())

	go func() { // heartbeat: a 1 ms ticker and how late it is
		next := time.Now().Add(time.Millisecond)
		for {
			time.Sleep(time.Until(next))
			if late := time.Since(next).Nanoseconds(); late > lateMax.Load() {
				lateMax.Store(late)
			}
			next = next.Add(time.Millisecond)
			if time.Until(next) < 0 {
				next = time.Now().Add(time.Millisecond)
			}
		}
	}()

	o := &order{ID: 7, Name: "cart", Items: []int{1, 2, 3}}
	end := time.Now().Add(time.Duration(*secs) * time.Second)
	for sec := 1; time.Now().Before(end); sec++ {
		var lat []int64
		stop := time.Now().Add(time.Second)
		for time.Now().Before(stop) {
			t := time.Now()
			sink += int64(work(len(lat), o))
			lat = append(lat, time.Since(t).Nanoseconds())
		}
		sort.Slice(lat, func(a, b int) bool { return lat[a] < lat[b] })
		n := len(lat)
		var sum int64
		for _, v := range lat {
			sum += v
		}
		fmt.Printf("sec=%d calls=%d mean_ns=%d p50_ns=%d p99_ns=%d max_ns=%d tick_late_max_us=%d\n",
			sec, n, sum/int64(n), lat[n/2], lat[n*99/100], lat[n-1], lateMax.Swap(0)/1000)
	}
}

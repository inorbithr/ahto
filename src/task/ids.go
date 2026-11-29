package task

import (
	"crypto/rand"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// crockford is the alphabet of a ULID.
const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// newID is a ULID: 48 bits of milliseconds and 80 random bits, 26 characters that
// sort by the time they were made.
func newID(now time.Time) string {
	var b [16]byte
	ms := uint64(now.UnixMilli())
	for i := 5; i >= 0; i-- {
		b[i] = byte(ms)
		ms >>= 8
	}
	_, _ = rand.Read(b[6:])
	// 128 bits as 26 base-32 digits, the first carrying 3 bits.
	var out [26]byte
	var hi, lo uint64
	for i := range 8 {
		hi = hi<<8 | uint64(b[i])
		lo = lo<<8 | uint64(b[8+i])
	}
	for i := 25; i >= 0; i-- {
		out[i] = crockford[lo&31]
		lo = lo>>5 | hi<<59
		hi >>= 5
	}
	return string(out[:])
}

// clock is a hybrid logical clock: wall milliseconds and a counter for the writes in
// one millisecond, written so that the text sorts as the clock does. It never runs
// backwards, also when the wall clock does or when an op from another node is ahead.
type clock struct {
	mu      sync.Mutex
	ms, n   int64
	nowFunc func() time.Time
}

const hlcFormat = "%015d-%05d"

// now is the next reading.
func (c *clock) now() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	wall := time.Now
	if c.nowFunc != nil {
		wall = c.nowFunc
	}
	ms := wall().UnixMilli()
	switch {
	case ms > c.ms:
		c.ms, c.n = ms, 0
	case c.n < 99999:
		c.n++
	default:
		c.ms, c.n = c.ms+1, 0
	}
	return fmt.Sprintf(hlcFormat, c.ms, c.n)
}

// observe moves the clock past a reading seen in an op.
func (c *clock) observe(hlc string) {
	ms, n, ok := parseHLC(hlc)
	if !ok {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if ms > c.ms || ms == c.ms && n > c.n {
		c.ms, c.n = ms, n
	}
}

// parseHLC reads a clock reading.
func parseHLC(s string) (ms, n int64, ok bool) {
	a, b, found := strings.Cut(s, "-")
	if !found || len(a) != 15 || len(b) != 5 {
		return 0, 0, false
	}
	ms, err1 := strconv.ParseInt(a, 10, 64)
	n, err2 := strconv.ParseInt(b, 10, 64)
	return ms, n, err1 == nil && err2 == nil
}

// hlcTime is the wall time of a clock reading.
func hlcTime(s string) time.Time {
	ms, _, _ := parseHLC(s)
	return time.UnixMilli(ms).UTC()
}

// digits are the digits of a rank, in byte order.
const digits = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// rankBetween is a rank after a and before b; a is "" for the start, b "" for the end.
// Ranks are fractions in base 62 compared as bytes, so there is always room between
// two (no rank ends in 0). It is the midpoint of fractional indexing.
func rankBetween(a, b string) string {
	if b == "" && a != "" {
		return rankAfter(a)
	}
	if b != "" && a >= b {
		// Two siblings with one rank, after a merge: anything after a will do, and
		// the id breaks the tie.
		return rankAfter(a)
	}
	return midpoint(a, b)
}

// rankAfter is a short rank after a: its first digit that is not the last one, plus
// one, so appending grows a rank by one character every 61 siblings or so.
func rankAfter(a string) string {
	for i := range len(a) {
		if a[i] != digits[len(digits)-1] {
			return a[:i] + string(digits[strings.IndexByte(digits, a[i])+1])
		}
	}
	return a + string(digits[len(digits)/2])
}

func midpoint(a, b string) string {
	if b != "" {
		n := 0
		for n < len(b) && digitAt(a, n) == b[n] {
			n++
		}
		if n > 0 {
			return b[:n] + midpoint(a[min(n, len(a)):], b[n:])
		}
	}
	da := 0
	if a != "" {
		da = strings.IndexByte(digits, a[0])
	}
	db := len(digits)
	if b != "" {
		db = strings.IndexByte(digits, b[0])
	}
	if db-da > 1 {
		return string(digits[(da+db)/2])
	}
	if len(b) > 1 {
		return b[:1]
	}
	rest := ""
	if a != "" {
		rest = a[1:]
	}
	return string(digits[da]) + midpoint(rest, "")
}

// digitAt is a[i], or the digit 0 past its end.
func digitAt(a string, i int) byte {
	if i < len(a) {
		return a[i]
	}
	return digits[0]
}

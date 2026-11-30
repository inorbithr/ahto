// Package xid stands in for github.com/rs/xid (go.mod replace, ADR 0015).
//
// ahto reaches rs/xid only through mochi-mqtt, which calls xid.New().String() once, to name
// an MQTT client that connected without a client ID. rs/xid reads a machine ID in a package
// variable at start-up; on macOS that runs `ioreg` in a child process, which cost 14 to 24 ms
// of every ahto command, also the ones that never open MQTT. This package keeps the same
// shape (12 bytes: a 4-byte big-endian Unix time, 5 random bytes, a 3-byte counter; 20
// characters of lower-case base32hex) and does no work until New is called.
package xid

import (
	"crypto/rand"
	"encoding/binary"
	"sync"
	"sync/atomic"
	"time"
)

// ID is a globally unique, sortable 12-byte identifier.
type ID [12]byte

const encoding = "0123456789abcdefghijklmnopqrstuv"

var (
	seed    = sync.OnceValue(func() (s [8]byte) { _, _ = rand.Read(s[:]); return s })
	counter atomic.Uint32
)

// New returns a new ID for the current time.
func New() ID { return NewWithTime(time.Now()) }

// NewWithTime returns a new ID for t.
func NewWithTime(t time.Time) ID {
	s := seed()
	var id ID
	binary.BigEndian.PutUint32(id[0:], uint32(t.Unix()))
	copy(id[4:9], s[:5])
	c := counter.Add(1) + binary.BigEndian.Uint32(s[4:])
	id[9], id[10], id[11] = byte(c>>16), byte(c>>8), byte(c)
	return id
}

// String returns the ID as 20 characters of lower-case base32hex, as rs/xid does.
func (id ID) String() string {
	var b [20]byte
	id.encode(&b)
	return string(b[:])
}

// Time returns the second the ID was made.
func (id ID) Time() time.Time {
	return time.Unix(int64(binary.BigEndian.Uint32(id[0:4])), 0)
}

func (id ID) encode(dst *[20]byte) {
	// 12 bytes are 96 bits: 19 full 5-bit groups and a last group of 1 bit, shifted left.
	var hi, lo uint64
	hi = binary.BigEndian.Uint64(id[0:8])
	lo = uint64(binary.BigEndian.Uint32(id[8:12])) << 32
	for i := range 20 {
		dst[i] = encoding[hi>>59]
		hi = hi<<5 | lo>>59
		lo <<= 5
	}
}

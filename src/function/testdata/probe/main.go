// Command probe is the module the function tests run: its arg "mode" picks a behaviour
// the runtime must handle (a loop, a leak, a wrong schema, a log flood, clocks).
// Output: blob_oid varchar, n int64.
package main

import (
	"crypto/rand"
	"encoding/binary"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/function/guest"
)

func init() { guest.Handle(run) }

var sink [][]byte

func run(req *guest.Request, host guest.Host) (*guest.Batch, error) {
	oids := req.Rows.Strings("blob_oid")
	n := make([]int64, len(oids))
	switch req.Args["mode"] {
	case "loop":
		for i := 0; ; i++ {
			n[0] += int64(i)
		}
	case "alloc":
		for {
			sink = append(sink, make([]byte, 1<<20))
		}
	case "badschema":
		return new(guest.Batch).AddStrings("blob_oid", oids).AddStrings("n", oids), nil
	case "stranger":
		return new(guest.Batch).AddStrings("blob_oid", []string{"not-an-input"}).AddInt64("n", []int64{1}), nil
	case "log":
		line := strings.Repeat("x", 1000)
		for range 100 {
			host.Log("%s", line)
		}
	case "query":
		b, err := host.Query(req.Args["sql"], 10)
		if err != nil {
			return nil, err
		}
		for i := range n {
			n[i] = int64(b.Rows)
		}
	case "sum":
		// What a module built before uint64 columns does: it reads column u as int64 and,
		// carelessly, goes on when the query fails.
		var sum int64
		if b, err := host.Query(req.Args["sql"], 10); err == nil {
			for _, v := range b.Ints("u") {
				sum += v
			}
		}
		for i := range n {
			n[i] = sum
		}
	case "clock":
		// The time and the random bytes a module sees: fixed by the host, so equal in
		// every run.
		var r [8]byte
		_, _ = rand.Read(r[:])
		for i := range n {
			n[i] = time.Now().UnixNano() ^ int64(binary.LittleEndian.Uint64(r[:])) //nolint:gosec // bits, not a size
		}
	case "fail":
		return nil, &guest.Error{Code: "custom", Message: "asked to fail"}
	}
	return new(guest.Batch).AddStrings("blob_oid", oids).AddInt64("n", n), nil
}

func main() {}

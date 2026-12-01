//go:build wasip1

// The ABI half of package guest: the exports the host calls and the imports it serves.
// Addresses are wasm32 pointers, so the conversions to uint32 are exact, and unsafe is
// how a module hands the host an address. unused does not see go:wasmexport roots.

//nolint:gosec,unused // see above
package guest

import (
	"fmt"
	"runtime"
	"unsafe"
)

// pinned holds the buffers the host asked for with ahto_alloc until the module has read
// them, so the garbage collector does not free them while only the host knows of them.
var pinned = map[uint32][]byte{}

// last is the most recent response; the host reads it after ahto_run returns, and it stays
// alive until the next run.
var last []byte

//go:wasmexport ahto_alloc
func ahtoAlloc(n uint32) uint32 {
	b := make([]byte, max(n, 1))
	p := uint32(uintptr(unsafe.Pointer(&b[0])))
	pinned[p] = b
	return p
}

// ahtoReadsUint64 tells the host that this module reads uint64 columns. A module without
// it gets them as int64, or an error when a value is above 2^63-1.
//
//go:wasmexport ahto_reads_uint64
func ahtoReadsUint64() uint32 { return 1 }

// take returns the buffer at p that the host has filled with n bytes and unpins it.
func take(p, n uint32) []byte {
	b, ok := pinned[p]
	if !ok || int(n) > len(b) {
		return nil
	}
	delete(pinned, p)
	return b[:n]
}

//go:wasmexport ahto_run
func ahtoRun(p, n uint32) uint64 {
	last = Run(take(p, n), wasmHost{})
	return pack(last)
}

func pack(b []byte) uint64 {
	if len(b) == 0 {
		return 0
	}
	return uint64(uint32(uintptr(unsafe.Pointer(&b[0]))))<<32 | uint64(len(b))
}

// hostCall passes b to a host import and returns the bytes the host wrote back.
func hostCall(imp func(p, n uint32) uint64, b []byte) []byte {
	var p uint32
	if len(b) > 0 {
		p = uint32(uintptr(unsafe.Pointer(&b[0])))
	}
	r := imp(p, uint32(len(b)))
	runtime.KeepAlive(b)
	return take(uint32(r>>32), uint32(r))
}

//go:wasmimport ahto read_blob
func hostReadBlob(p, n uint32) uint64

//go:wasmimport ahto query
func hostQuery(p, n uint32) uint64

//go:wasmimport ahto log
func hostLog(p, n uint32)

type wasmHost struct{}

func (wasmHost) ReadBlob(oid string) ([]byte, error) {
	return readReadBlobResponse(hostCall(hostReadBlob, appendReadBlobRequest(nil, oid)))
}

func (wasmHost) Query(sql string, limit int) (*Batch, error) {
	return readQueryResponse(hostCall(hostQuery, appendQueryRequest(nil, sql, int32(min(limit, 1<<31-1)))))
}

func (wasmHost) Log(format string, args ...any) {
	b := []byte(fmt.Sprintf(format, args...))
	if len(b) == 0 {
		return
	}
	hostLog(uint32(uintptr(unsafe.Pointer(&b[0]))), uint32(len(b)))
	runtime.KeepAlive(b)
}

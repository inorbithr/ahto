package parquet

import (
	"sync"

	"github.com/klauspost/compress/zstd"
	"github.com/parquet-go/parquet-go/format"
)

// zstdWindow is the most bytes back a match may reach. A parquet page is compressed on
// its own and stays under 1 MiB, so a longer window finds nothing more; the encoder's
// default of 8 MiB only makes every encoder hold 8 MiB of history.
const zstdWindow = 1 << 20

// zstdCodec writes standard zstd frames, so DuckDB and any other reader decode them as
// usual. parquet-go's own codec hands every page to one encoder shared by all writers,
// which split its work over GOMAXPROCS goroutines; on a parse with one writer per core
// that is a lock and a hand-off per page. Here each page takes a single-threaded encoder
// from a stack and gives it back: the most recently used one, whose tables are warm, so
// the stack grows only to the number of pages compressed at once (2026-11-30).
type zstdCodec struct {
	mu   sync.Mutex
	free []*zstd.Encoder
	dec  func() *zstd.Decoder
}

func newZstdCodec() *zstdCodec {
	return &zstdCodec{dec: sync.OnceValue(func() *zstd.Decoder {
		d, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(0), zstd.WithDecoderLowmem(true))
		if err != nil {
			panic(err) // the options are constants
		}
		return d
	})}
}

func newZstdEncoder() *zstd.Encoder {
	e, err := zstd.NewWriter(nil,
		zstd.WithEncoderConcurrency(1),
		zstd.WithEncoderLevel(zstd.SpeedDefault),
		zstd.WithWindowSize(zstdWindow),
		zstd.WithLowerEncoderMem(true),
		zstd.WithZeroFrames(true),
		zstd.WithEncoderCRC(false),
	)
	if err != nil {
		panic(err) // the options are constants
	}
	return e
}

func (*zstdCodec) String() string                            { return "ZSTD" }
func (*zstdCodec) CompressionCodec() format.CompressionCodec { return format.Zstd }

func (c *zstdCodec) Encode(dst, src []byte) ([]byte, error) {
	c.mu.Lock()
	var e *zstd.Encoder
	if n := len(c.free); n > 0 {
		e, c.free = c.free[n-1], c.free[:n-1]
	}
	c.mu.Unlock()
	if e == nil {
		e = newZstdEncoder()
	}
	out := e.EncodeAll(src, dst[:0])
	c.mu.Lock()
	c.free = append(c.free, e)
	c.mu.Unlock()
	return out, nil
}

func (c *zstdCodec) Decode(dst, src []byte) ([]byte, error) {
	return c.dec().DecodeAll(src, dst[:0])
}

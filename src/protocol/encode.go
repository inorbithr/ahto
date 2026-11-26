package protocol

import (
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/klauspost/compress/gzip"
	"github.com/klauspost/compress/zstd"
)

// The content codings Encoding picks from, best first.
const (
	EncodingZstd = "zstd"
	EncodingGzip = "gzip"
)

// Encoding is the content coding to answer r with: zstd when its Accept-Encoding takes
// it, else gzip, else "" for none. A coding with q=0 is refused; "*" takes gzip.
func Encoding(r *http.Request) string {
	var zstdOK, gzipOK bool
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		name, params, _ := strings.Cut(part, ";")
		if !acceptable(params) {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(name)) {
		case EncodingZstd:
			zstdOK = true
		case EncodingGzip, "x-gzip", "*":
			gzipOK = true
		}
	}
	switch {
	case zstdOK:
		return EncodingZstd
	case gzipOK:
		return EncodingGzip
	}
	return ""
}

// acceptable reports whether the parameters of one Accept-Encoding entry leave q above 0.
func acceptable(params string) bool {
	for p := range strings.SplitSeq(params, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
		if ok && strings.EqualFold(k, "q") {
			q, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			return err == nil && q > 0
		}
	}
	return true
}

// EncodedETag is the entity tag of an answer sent with enc: each coding is its own
// representation, so a cache never serves one coding's bytes under another's tag.
func EncodedETag(etag, enc string) string {
	if enc == "" || !strings.HasSuffix(etag, `"`) {
		return etag
	}
	return etag[:len(etag)-1] + "-" + enc + `"`
}

// EncodedWriter compresses a body with one content coding. It sets Content-Encoding when
// the status is written, so an answer written to the writer below (an error before the
// body) goes out plain. Close ends the stream; call it after the last write.
type EncodedWriter struct {
	http.ResponseWriter
	enc    string
	z      io.WriteCloser
	put    func()
	header bool
}

// Encode answers through w with the coding enc ("" writes as it is). It always adds
// Vary: Accept-Encoding, because the answer depends on it.
func Encode(w http.ResponseWriter, enc string) *EncodedWriter {
	w.Header().Add("Vary", "Accept-Encoding")
	return &EncodedWriter{ResponseWriter: w, enc: enc}
}

// WriteHeader marks the answer as encoded unless it has no body.
func (e *EncodedWriter) WriteHeader(code int) {
	if !e.header {
		e.header = true
		if e.enc != "" && code != http.StatusNoContent && code != http.StatusNotModified && code >= http.StatusOK {
			h := e.Header()
			h.Set("Content-Encoding", e.enc)
			h.Del("Content-Length")
		} else {
			e.enc = ""
		}
	}
	e.ResponseWriter.WriteHeader(code)
}

func (e *EncodedWriter) Write(b []byte) (int, error) {
	if !e.header {
		e.WriteHeader(http.StatusOK)
	}
	if e.enc == "" {
		return e.ResponseWriter.Write(b)
	}
	if e.z == nil {
		e.z, e.put = encoder(e.enc, e.ResponseWriter)
	}
	return e.z.Write(b)
}

// Flush sends what the coder holds, then flushes the writer below.
func (e *EncodedWriter) Flush() {
	if !e.header {
		// Flushing sends the status, so it must carry the coding.
		e.WriteHeader(http.StatusOK)
	}
	if f, ok := e.z.(interface{ Flush() error }); ok {
		_ = f.Flush()
	}
	_ = http.NewResponseController(e.ResponseWriter).Flush()
}

// Close ends the encoded stream and gives the coder back to its pool.
func (e *EncodedWriter) Close() error {
	if e.z == nil {
		if !e.header || e.enc == "" {
			return nil
		}
		// An encoded answer with no body still needs an empty stream to decode.
		e.z, e.put = encoder(e.enc, e.ResponseWriter)
	}
	err := e.z.Close()
	e.put()
	e.z, e.put = nil, nil
	return err
}

// Unwrap lets http.ResponseController reach the writer below.
func (e *EncodedWriter) Unwrap() http.ResponseWriter { return e.ResponseWriter }

// The coders are pooled: a zstd encoder holds megabytes of tables.
var (
	zstdPool = sync.Pool{New: func() any {
		z, _ := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithEncoderLevel(zstd.SpeedDefault))
		return z
	}}
	gzipPool = sync.Pool{New: func() any {
		z, _ := gzip.NewWriterLevel(nil, gzip.DefaultCompression)
		return z
	}}
)

// encoder takes a coder for enc writing to w from its pool; put gives it back.
func encoder(enc string, w io.Writer) (io.WriteCloser, func()) {
	if enc == EncodingZstd {
		z := zstdPool.Get().(*zstd.Encoder)
		z.Reset(w)
		return z, func() { zstdPool.Put(z) }
	}
	z := gzipPool.Get().(*gzip.Writer)
	z.Reset(w)
	return z, func() { gzipPool.Put(z) }
}

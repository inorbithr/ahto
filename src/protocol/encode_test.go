package protocol

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/klauspost/compress/gzip"
	"github.com/klauspost/compress/zstd"
)

func TestEncoding(t *testing.T) {
	for accept, want := range map[string]string{
		"":                      "",
		"identity":              "",
		"br":                    "",
		"gzip":                  EncodingGzip,
		"x-gzip":                EncodingGzip,
		"*":                     EncodingGzip,
		"gzip, deflate, br":     EncodingGzip,
		"gzip;q=0.1, zstd":      EncodingZstd,
		"ZSTD":                  EncodingZstd,
		"zstd;q=0, gzip":        EncodingGzip,
		"zstd;q=0, gzip;q=0.0":  "",
		"zstd; q=0.5":           EncodingZstd,
		"gzip;q=nope":           "",
		"br;q=1.0, zstd ; q=1 ": EncodingZstd,
	} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		r.Header.Set("Accept-Encoding", accept)
		if got := Encoding(r); got != want {
			t.Errorf("Accept-Encoding %q: %q, want %q", accept, got, want)
		}
	}
}

func TestEncodedETag(t *testing.T) {
	for _, c := range []struct{ etag, enc, want string }{
		{`"abc"`, "", `"abc"`},
		{`"abc"`, EncodingZstd, `"abc-zstd"`},
		{`W/"abc"`, EncodingGzip, `W/"abc-gzip"`},
		{"", EncodingGzip, ""},
	} {
		if got := EncodedETag(c.etag, c.enc); got != c.want {
			t.Errorf("EncodedETag(%q, %q) = %q, want %q", c.etag, c.enc, got, c.want)
		}
	}
}

// decode undoes the coding enc of body.
func decode(t *testing.T, enc string, body []byte) []byte {
	t.Helper()
	var r io.Reader
	switch enc {
	case EncodingZstd:
		d, err := zstd.NewReader(bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		r = d
	case EncodingGzip:
		d, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r = d
	default:
		return body
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("decoding %s: %v", enc, err)
	}
	return out
}

func TestEncodeRoundTrip(t *testing.T) {
	big := bytes.Repeat([]byte("path,kind,size,lines\nsrc/main.go,file,1024,40\n"), 20000)
	for _, enc := range []string{"", EncodingGzip, EncodingZstd} {
		for name, body := range map[string][]byte{"big": big, "empty": nil} {
			// Twice, so the second run takes a coder back from the pool.
			for range 2 {
				w := httptest.NewRecorder()
				e := Encode(w, enc)
				e.Header().Set("Content-Length", "123")
				for rest := body; len(rest) > 0; {
					n := min(4096, len(rest))
					if _, err := e.Write(rest[:n]); err != nil {
						t.Fatal(err)
					}
					rest = rest[n:]
				}
				e.Flush()
				if len(body) == 0 {
					e.WriteHeader(http.StatusOK)
				}
				if err := e.Close(); err != nil {
					t.Fatal(err)
				}
				h := w.Result().Header
				if h.Get("Content-Encoding") != enc || h.Get("Vary") != "Accept-Encoding" {
					t.Fatalf("%s %q: headers %v", name, enc, h)
				}
				if enc != "" && h.Get("Content-Length") != "" {
					t.Errorf("%s %q: Content-Length kept: %v", name, enc, h)
				}
				if enc != "" && len(body) > 0 && w.Body.Len() >= len(body)/4 {
					t.Errorf("%s %q: %d bytes from %d", name, enc, w.Body.Len(), len(body))
				}
				if got := decode(t, enc, w.Body.Bytes()); !bytes.Equal(got, body) {
					t.Errorf("%s %q: %d bytes back, want %d", name, enc, len(got), len(body))
				}
			}
		}
	}
}

func TestEncodeNoBody(t *testing.T) {
	for _, code := range []int{http.StatusNotModified, http.StatusNoContent} {
		w := httptest.NewRecorder()
		e := Encode(w, EncodingZstd)
		e.WriteHeader(code)
		if err := e.Close(); err != nil {
			t.Fatal(err)
		}
		if got := w.Result().Header.Get("Content-Encoding"); got != "" || w.Body.Len() != 0 {
			t.Errorf("%d: Content-Encoding %q, %d bytes", code, got, w.Body.Len())
		}
	}
	// Nothing written at all: Close writes nothing, the caller answered elsewhere.
	w := httptest.NewRecorder()
	if err := Encode(w, EncodingGzip).Close(); err != nil || w.Body.Len() != 0 {
		t.Errorf("unused writer: %v, %d bytes", err, w.Body.Len())
	}
}

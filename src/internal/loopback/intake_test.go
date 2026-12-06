package loopback

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestIntake: the guard refuses a wrong method, a page and a foreign Host, and the body
// read is bounded with or without a declared length and takes exactly Limit.
func TestIntake(t *testing.T) {
	const limit = 16
	in := Intake{Method: http.MethodPost, Page: true, Local: true, Limit: limit, Say: Say{Method: "m", Page: "p", Host: "h", Large: "l", Unreadable: "u"}}
	body := func(n int) string { return strings.Repeat("a", n) }
	cases := []struct {
		name, method, host, body string
		origin                   bool
		chunked                  bool
		code                     int
	}{
		{"exact limit", "POST", "localhost:1", body(limit), false, false, 200},
		{"exact limit chunked", "POST", "127.0.0.1:1", body(limit), false, true, 200},
		{"empty", "POST", "[::1]:1", "", false, false, 200},
		{"wrong method", "GET", "localhost", "", false, false, 405},
		{"a page", "POST", "localhost", "a", true, false, 403},
		{"foreign host", "POST", "example.test", "a", false, false, 403},
		{"over with length", "POST", "localhost", body(limit + 1), false, false, 413},
		{"over chunked", "POST", "localhost", body(limit + 1), false, true, 413},
		{"far over chunked", "POST", "localhost", body(8 * limit), false, true, 413},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var r io.Reader = strings.NewReader(c.body)
			if c.chunked {
				r = io.MultiReader(r) // hides the length, as a chunked body is
			}
			req := httptest.NewRequestWithContext(t.Context(), c.method, "http://"+c.host+"/", r)
			if c.chunked {
				req.ContentLength = -1
			}
			if c.origin {
				req.Header.Set("Origin", "x")
			}
			w := httptest.NewRecorder()
			got, ok := in.Body(w, req, make([]byte, 0, 4))
			if c.code == 200 {
				if !ok || w.Code != 200 || string(got) != c.body {
					t.Fatalf("ok=%v code=%d body=%q", ok, w.Code, got)
				}
				return
			}
			if ok || w.Code != c.code {
				t.Fatalf("ok=%v code=%d, want %d", ok, w.Code, c.code)
			}
		})
	}
	t.Run("a warm buffer allocates nothing", func(t *testing.T) {
		buf := make([]byte, 0, limit+1)
		data := []byte(body(limit))
		src := bytes.NewReader(data)
		if n := testing.AllocsPerRun(20, func() {
			src.Reset(data)
			buf, _ = in.Append(buf[:0], src)
		}); n != 0 {
			t.Errorf("%v allocs", n)
		}
	})
}

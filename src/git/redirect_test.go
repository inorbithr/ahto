package git

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestSameHostURL(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/old/info/refs":
			http.Redirect(w, r, "/new/info/refs?service=git-upload-pack", http.StatusMovedPermanently)
		case "/away/info/refs":
			http.Redirect(w, r, other.URL+"/info/refs?service=git-upload-pack", http.StatusFound)
		}
	}))
	defer srv.Close()
	ctx := context.Background()

	if got, err := SameHostURL(ctx, srv.URL+"/old"); err != nil || got != srv.URL+"/new" {
		t.Errorf("same-host redirect = %q, %v; want %s/new", got, err, srv.URL)
	}
	if got, err := SameHostURL(ctx, srv.URL+"/plain"); err != nil || got != srv.URL+"/plain" {
		t.Errorf("no redirect = %q, %v; want the address back", got, err)
	}
	if _, err := SameHostURL(ctx, srv.URL+"/away"); !errors.Is(err, ErrRedirectedAway) {
		t.Errorf("redirect to another host: err = %v, want ErrRedirectedAway", err)
	}
	if elsewhere.Load() != 0 {
		t.Errorf("the other host was asked %d times", elsewhere.Load())
	}
	if got, err := SameHostURL(ctx, "ssh://git@example.com/a/b"); err != nil || got != "ssh://git@example.com/a/b" {
		t.Errorf("ssh = %q, %v", got, err)
	}
}

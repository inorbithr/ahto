package redirect

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func req(t *testing.T, raw string) *http.Request {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Request{URL: u}
}

func TestPolicy(t *testing.T) {
	via := func(raws ...string) []*http.Request {
		var v []*http.Request
		for _, r := range raws {
			v = append(v, req(t, r))
		}
		return v
	}
	nine := make([]*http.Request, MaxHops)
	for i := range nine {
		nine[i] = req(t, "https://a.example/x")
	}
	for _, c := range []struct {
		name string
		p    Policy
		to   string
		via  []*http.Request
		want error
	}{
		{"same host path move", Policy{}, "https://a.example/new", via("https://a.example/old"), nil},
		{"http to https", Policy{}, "https://a.example/old", via("http://a.example/old"), nil},
		{"another host", Policy{}, "https://b.example/old", via("https://a.example/old"), ErrCrossHost},
		{"another port", Policy{}, "https://a.example:8443/old", via("https://a.example/old"), ErrCrossHost},
		{"downgrade", Policy{}, "http://a.example/old", via("https://a.example/old"), ErrDowngrade},
		{"too many", Policy{}, "https://a.example/x", nine, ErrTooMany},
		{"none", Policy{None: true}, "https://a.example/new", via("https://a.example/old"), http.ErrUseLastResponse},
		{"any host", Policy{AnyHost: true}, "https://cdn.example/x", via("https://a.example/x"), nil},
		{"any host still checks hops", Policy{AnyHost: true}, "https://cdn.example/x", nine, ErrTooMany},
	} {
		if got := c.p.Check(req(t, c.to), c.via); !errors.Is(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	bad := errors.New("scheme")
	p := Policy{AnyHost: true, Scheme: func(*url.URL) error { return bad }}
	if err := p.Check(req(t, "http://x.example/"), via("https://a.example/")); !errors.Is(err, bad) {
		t.Errorf("scheme hook: %v", err)
	}
}

// A real client: the other host is never asked.
func TestClientStopsAtAnotherHost(t *testing.T) {
	asked := 0
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked++ }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusFound)
	}))
	defer srv.Close()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := Policy{}.Client(nil).Do(r)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, ErrCrossHost) || asked != 0 {
		t.Errorf("err %v, other host asked %d times", err, asked)
	}
}

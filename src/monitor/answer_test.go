package monitor

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"

	monitorv1 "github.com/inorbithr/ahto/sdk/go/ahto/monitor/v1"
	"github.com/inorbithr/ahto/src/config"
)

// A secret in the forms the rules know, put together here so that no scanner takes this file for one.
var testToken = "ghp_" + strings.Repeat("a1B2c3D4e5", 4)[:36]

// testPair is of a kind whose rule wants the start of a word: an id and its key.
var testPair = "AKIA" + "Q3ZP7LMW2XKD5RTV" + "\n" + "q8Zt3VbN6mKx1RsW" + "/4yLc9HfTj2GdPe7" + "Ua5oXi0B"

// says answers 503 with one body.
func says(t *testing.T, kind, body string, packed bool) *Item {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if kind != "" {
			w.Header().Set("Content-Type", kind)
		} else {
			w.Header()["Content-Type"] = nil
		}
		w.Header().Set("Set-Cookie", "session=hidden")
		if packed {
			w.Header().Set("Content-Encoding", "gzip")
			w.WriteHeader(http.StatusServiceUnavailable)
			z := gzip.NewWriter(w)
			_, _ = z.Write([]byte(body))
			_ = z.Close()
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &Item{Kind: KindHTTP, Target: srv.URL, TimeoutMS: 2000}
}

func openProber() *NetProber {
	p := NewNetProber()
	p.strict, p.showable = p.open, func(netip.Addr) bool { return true } // the test's servers are on loopback
	return p
}

func TestWhatTheServerSaid(t *testing.T) {
	long := strings.Repeat("word ", 4000)
	for _, tc := range []struct {
		what, kind, body, want string
		packed                 bool
	}{
		{"plain text", "text/plain; charset=utf-8", "database\n\tis  down\r\n", "database is down", false},
		{"no charset", "text/plain", "down", "down", false},
		{"JSON", "application/json", `{"error":"no database"}`, `{"error":"no database"}`, false},
		{"a JSON of its own name", "application/problem+json", `{"title":"no"}`, `{"title":"no"}`, false},
		{"XML", "application/xml", "<e>no</e>", "<e>no</e>", false},
		{"packed", "text/plain", "packed and down", "packed and down", true},
		{"of a page the title", "text/html", "<html><head><TITLE lang=en>503 &ndash; Shop &amp; more</Title></head><body>inside</body>", "503 – Shop & more", false},
		{"a page without a title", "text/html", "<html><body>inside</body>", "", false},
		{"a title without an end", "text/html", "<title>half", "", false},
		{"a title in a comment that never opens", "text/html", "<title", "", false},
		{"a picture", "image/png", "text", "", false},
		{"no type", "", "text", "", false},
		{"another charset", "text/plain; charset=latin1", "text", "", false},
		{"not UTF-8", "text/plain", "a\xff\xfeb", "", false},
		{"nothing", "text/plain", "", "", false},
		{"control and direction characters", "text/plain", "a\x1b[2J\x00b\u009bc\u202ed\u200be\u2066f\u00adg", "a[2Jbcdefg", false},
		{"a token", "text/plain", "token " + testToken + " is wrong", "token [secret] is wrong", false},
		{"a token with a character nobody sees", "text/plain", "token " + testToken[:12] + "\u200b" + testToken[12:] + " is wrong", "", false},
		{"a token behind a character that ends a word", "text/plain", "id\x00" + testPair + "\x1b[0m is wrong", "", false},
		{"a token with a variation selector in it", "text/plain", "token " + testToken[:12] + "\ufe0f" + testToken[12:] + " is wrong", "", false},
		{"coloured output with a token", "text/plain", "\x1b[31mbad token\x1b[0m " + testToken + " \x1b[1mgone", "[31mbad token[0m [secret] [1mgone", false},
		{"a token behind an escaped line", "application/json", `{"error":"no\n` + testToken + `"}`, `{"error":"no [secret]"}`, false},
		{"an address in escaped JSON", "application/json", `{"at":"https:\/\/bob:hunter2@db.example.com\/x"}`, `{"at":"https://***@db.example.com/x"}`, false},
		{"a token in a title, written as entities", "text/html", "<title>bad " + strings.Replace(testToken, "_", "&#95;", 1) + "</title>", "bad [secret]", false},
		{"an address with a password", "text/plain", "cannot reach https://bob:hunter2@db.example.com/x?key=abc now", "cannot reach https://***@db.example.com/x now", false},
		{"a long one", "text/plain", long, strings.TrimSpace(long[:maxText]), false},
		{"a token over the first cut", "text/plain", strings.Repeat("x", maxText-8) + " " + testToken, strings.Repeat("x", maxText-8) + " [secret", false},
	} {
		t.Run(tc.what, func(t *testing.T) {
			t.Parallel()
			r := openProber().Probe(t.Context(), says(t, tc.kind, tc.body, tc.packed), false)
			if r.OK || r.Class != ClassStatus || r.Detail == nil || r.Detail.HTTPStatus != 503 {
				t.Fatalf("%+v", r)
			}
			if got := strings.TrimSpace(r.Detail.Text); got != tc.want {
				t.Errorf("%q, want %q", got, tc.want)
			}
		})
	}
}

// Wherever a secret stands in a long answer, no part of it is shown.
func TestNoHalfSecretIsShown(t *testing.T) {
	key := "-----BEGIN RSA PRIVATE " + "KEY-----\n" + strings.Repeat("MIIEpAIBAAKCAQEA7bq0Zc3hPl1vWQeN5sYt8uRk2fGd9xLm4jTo6iBw1aSgHy\n", 50) + "-----END RSA PRIVATE " + "KEY-----\n"
	for at := 0; at < maxRead+100; at += 37 {
		body := strings.Repeat("- ", at/2) + testToken + strings.Repeat(" -", 3000)
		if got := cutAsRead(body); strings.Contains(got, testToken[:8]) {
			t.Fatalf("a token at %d: %q", at, got)
		}
	}
	// A character nobody sees, at every place of a secret.
	slack := "xoxb-" + "263594206564-" + "2343594206574-" + "FGqddMF8t08v8N7Oq4i57vs1"
	for _, secret := range []string{testToken, testPair, slack, "https://db.example.com/x?token=" + slack[30:], `password="` + slack[32:] + `"`} {
		for at := range len(secret) + 1 {
			for _, c := range []string{"\x00", "\u200b", "\ufe0f", "\r"} {
				got := short("failed: "+secret[:at]+c+secret[at:]+" is wrong", false)
				for i := 0; i+8 <= len(secret); i++ {
					if piece := secret[i : i+8]; strings.Contains(got, piece) && !strings.Contains(short("failed: "+secret+" is wrong", false), piece) {
						t.Fatalf("%+q at %d of %d shows %q", c, at, len(secret), piece)
					}
				}
			}
		}
	}
	// A key whose end was not read goes out from its first line on.
	for _, body := range []string{key + key + key + key, strings.Repeat("- ", 1000) + key + key + key, strings.ReplaceAll(key+key+key+key, "\n", `\n`)} {
		body = strings.ReplaceAll(body, "-----END RSA PRIVATE "+"KEY-----", "MIIE")
		if got := cutAsRead(body); strings.Contains(got, "MIIE") {
			t.Errorf("a key without an end: %q", got)
		}
	}
	// Masks make the text much shorter: what follows them comes to the front.
	for n := range 3 {
		body := strings.Repeat(key, n) + strings.Repeat("- ", 100) + testToken + " " + key + strings.Repeat("- ", 3000)
		if got := cutAsRead(body); strings.Contains(got, "MIIE") || strings.Contains(got, testToken[:8]) {
			t.Errorf("%d keys: %q", n, got)
		}
	}
}

// cutAsRead is short of what textOf reads of body.
func cutAsRead(body string) string {
	if len(body) > maxRead {
		return short(body[:maxRead], true)
	}
	return short(body, false)
}

func TestTextOnlyOfAPublicAddress(t *testing.T) {
	it := says(t, "text/plain", "inside", false)
	if r := openProber().Probe(t.Context(), it, false); r.Detail.Text != "inside" {
		t.Fatalf("%+v", r.Detail)
	}
	if r := openProber().Probe(t.Context(), it, true); r.Class != ClassStatus || r.Detail.HTTPStatus != 503 || r.Detail.Text != "" {
		t.Errorf("a private monitor: %+v", r.Detail)
	}
	p := openProber()
	p.showable = NewNetProber().showable
	if r := p.Probe(t.Context(), it, false); r.Class != ClassStatus || r.Detail.Text != "" {
		t.Errorf("an address of this machine: %+v", r.Detail)
	}
	for a, want := range map[string]bool{"127.0.0.1": false, "10.1.2.3": false, "169.254.169.254": false, "::1": false, "fd00::1": false, "1.1.1.1": true} {
		if got := p.showable(netip.MustParseAddr(a)); got != want {
			t.Errorf("%s: %v", a, got)
		}
	}
	own, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range own {
		if n, ok := a.(*net.IPNet); ok {
			if ip, ok := netip.AddrFromSlice(n.IP); ok && p.showable(ip.Unmap()) {
				t.Errorf("the text of this machine's own %s may be shown", ip)
			}
		}
	}
}

func TestPartsOfACheck(t *testing.T) {
	const pause = 60 * time.Millisecond
	slow := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(pause)
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		time.Sleep(pause)
		_, _ = w.Write([]byte("done"))
	}))
	defer slow.Close()
	p := NewNetProber()
	p.open = slow.Client()
	r := p.Probe(t.Context(), &Item{Kind: KindHTTP, Target: slow.URL, TimeoutMS: 5000}, true)
	if d := r.Detail; !r.OK || d == nil || d.Parts.Wait < 55 || d.Parts.Receive < 55 || d.Parts.DNS != 0 || d.Text != "" || d.HTTPStatus != 200 {
		t.Errorf("https: %+v %+v", r, r.Detail)
	}
	silent := listen(t) // the system takes the connection, nobody answers
	for _, tc := range []struct {
		kind, target string
		in           func(Parts) uint16
	}{
		{KindHTTP, "http://", func(p Parts) uint16 { return p.Wait }},
		{KindHTTP, "https://", func(p Parts) uint16 { return p.TLS }},
		{KindGRPC, "grpcs://", func(p Parts) uint16 { return p.TLS }},
	} {
		r := NewNetProber().Probe(t.Context(), &Item{Kind: tc.kind, Target: tc.target + silent.Addr().String(), TimeoutMS: 200}, true)
		if r.Class != ClassTimeout || r.Detail == nil || tc.in(r.Detail.Parts) < 180 || tc.in(r.Detail.Parts) > 1000 {
			t.Errorf("%s: %+v %+v", tc.target, r, r.Detail)
		}
	}
	if r := NewNetProber().Probe(t.Context(), &Item{Kind: KindTCP, Target: silent.Addr().String(), TimeoutMS: 200}, true); !r.OK || r.Detail == nil || r.Detail.Parts.Wait != 0 {
		t.Errorf("tcp: %+v %+v", r, r.Detail)
	}
	// gRPC: the name of the code or the status, never the server's text.
	hs := health.NewServer()
	hs.SetServingStatus("a", healthpb.HealthCheckResponse_NOT_SERVING)
	for target, want := range map[string]string{
		grpcServer(t, hs) + "/a": "NOT_SERVING", grpcServer(t, hs) + "/b": "NotFound", grpcServer(t, nil): "Unimplemented",
		grpcServer(t, refuses(codes.Unauthenticated)): "Unauthenticated", grpcServer(t, refuses(codes.Internal), grpc.MaxConcurrentStreams(9)): "",
	} {
		r := NewNetProber().Probe(t.Context(), &Item{Kind: KindGRPC, Target: "grpc://" + target, TimeoutMS: 2000}, true)
		if r.OK || r.Detail == nil || r.Detail.GRPCStatus != want || r.Detail.Text != "" {
			t.Errorf("%s: %+v %+v", want, r, r.Detail)
		}
	}
}

// saidProber fails with one text, or passes.
type saidProber struct{ text string }

func (p *saidProber) Probe(context.Context, *Item, bool) Result {
	if p.text == "" {
		return Result{OK: true, LatencyMS: 3, StatusClass: 2, Detail: &Detail{HTTPStatus: 200, Parts: Parts{Wait: 3}}}
	}
	return Result{LatencyMS: 9, StatusClass: 5, Class: ClassStatus, Detail: &Detail{HTTPStatus: 503, Text: p.text, Parts: Parts{DNS: 1, Connect: 2, TLS: 3, Wait: 4, Receive: 5}}}
}

func TestGetLastFailure(t *testing.T) {
	p := &saidProber{}
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	s := newService(t, &memStore{}, Settings{})
	s.opts.Now, s.run.now, s.run.prober = c.Now, c.Now, p
	if err := add(s, "shop", "https://example.com/", 60, false); err != nil {
		t.Fatal(err)
	}
	ask := func() *monitorv1.LastFailure {
		t.Helper()
		out, err := s.GetLastFailure(t.Context(), &monitorv1.GetLastFailureRequest{Id: "shop"})
		if err != nil {
			t.Fatal(err)
		}
		return out.GetFailure()
	}
	run := func(text string, parts bool) *monitorv1.RunOnceResponse {
		t.Helper()
		p.text = text
		c.Add(time.Minute)
		out, err := s.RunOnce(t.Context(), &monitorv1.RunOnceRequest{Id: "shop", Parts: parts})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if f := ask(); f != nil {
		t.Errorf("before any check: %v", f)
	}
	if out := run("", false); out.GetParts() != nil || ask() != nil {
		t.Errorf("after a pass: %v %v", out, ask())
	}
	if out := run("no database", true); out.GetParts().GetTlsMs() != 3 || strings.Contains(fmt.Sprint(out), "no database") {
		t.Errorf("the answer of a run: %v", out)
	}
	at := c.Now()
	run("", false) // a pass does not take it away
	f := ask()
	if f.GetText() != "no database" || f.GetHttpStatus() != 503 || f.GetLatencyMs() != 9 || f.GetParts().GetReceiveMs() != 5 ||
		f.GetErrorClass() != monitorv1.ErrorClass_ERROR_CLASS_STATUS || !f.GetAt().AsTime().Equal(at) {
		t.Errorf("%v", f)
	}
	for _, out := range []any{must(s.ListMonitors(t.Context(), &monitorv1.ListMonitorsRequest{})), must(s.GetMonitor(t.Context(), &monitorv1.GetMonitorRequest{Id: "shop"})),
		must(s.ListRuns(t.Context(), &monitorv1.ListRunsRequest{Id: "shop"}))} {
		if strings.Contains(fmt.Sprint(out), "no database") {
			t.Errorf("the text stands in another answer: %v", out)
		}
	}
	// Any change ends it.
	if _, err := change(s, "shop", &monitorv1.Monitor{IntervalSecs: 90}, "interval_secs"); err != nil {
		t.Fatal(err)
	}
	if f := ask(); f != nil {
		t.Errorf("after a change: %v", f)
	}
	s.opts.Public = true
	if _, err := s.GetLastFailure(t.Context(), &monitorv1.GetLastFailureRequest{Id: "shop"}); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("on a public gateway: %v", err)
	}
	s.opts.Public = false
	if _, err := s.GetLastFailure(t.Context(), &monitorv1.GetLastFailureRequest{Id: "none"}); status.Code(err) != codes.NotFound {
		t.Errorf("no such monitor: %v", err)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// A monitor a later ahto saved is kept with every key, paused; a key without a format is a mistake.
func TestAMonitorOfALaterFormatIsKept(t *testing.T) {
	const later = `monitors:
  allow_private: false
  items:
    - {id: mon_later, name: later, kind: carrier-pigeon, target: "http://10.0.0.1/", interval_secs: 60, format: 2, expect_text: hello, more: {a: [1, 2]}}
    - {id: mon_now, name: now, kind: tcp, target: "example.com:443", interval_secs: 60}
`
	load := func(text string) (Settings, error) {
		path := filepath.Join(t.TempDir(), "ahto.yaml")
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := config.Load[testFile](t.Context(), config.Test, config.Optional(path))
		if err != nil {
			return Settings{}, err
		}
		f.Monitors.Dir = t.TempDir()
		return f.Monitors, f.Monitors.Validate()
	}
	set, err := load(later)
	if err != nil {
		t.Fatal(err)
	}
	st := &memStore{}
	for i := range set.Items {
		st.items = append(st.items, must(toMap(set.Items[i])))
	}
	set.Dir = t.TempDir()
	s := newService(t, st, set)
	got := must(s.GetMonitor(t.Context(), &monitorv1.GetMonitorRequest{Id: "later"})).GetMonitor()
	if !got.GetPaused() || got.GetHealth() != monitorv1.Health_HEALTH_PAUSED || got.GetKind() != monitorv1.MonitorKind_MONITOR_KIND_UNSPECIFIED || !got.GetRemovable() {
		t.Errorf("%v", got)
	}
	if _, err := s.RunOnce(t.Context(), &monitorv1.RunOnceRequest{Id: "later"}); !errors.Is(err, errLater) {
		t.Errorf("run: %v", err)
	}
	if _, err := change(s, "later", &monitorv1.Monitor{Name: "x"}, "name"); !errors.Is(err, errLater) {
		t.Errorf("change: %v", err)
	}
	if _, err := change(s, "now", &monitorv1.Monitor{IntervalSecs: 90}, "interval_secs"); err != nil {
		t.Error(err)
	}
	row, _ := st.items[0].(map[string]any)
	if row["expect_text"] != "hello" || row["more"] == nil || row["format"] == nil || row["target"] != "http://10.0.0.1/" || row["paused"] != nil {
		t.Errorf("the saved monitor is now %v", row)
	}
	if _, err := s.RemoveMonitor(t.Context(), &monitorv1.RemoveMonitorRequest{Id: "later"}); err != nil || len(st.items) != 1 {
		t.Errorf("remove: %v, %d left", err, len(st.items))
	}
	for _, bad := range []string{
		strings.Replace(later, "format: 2, ", "", 1), strings.Replace(later, "format: 2", "format: 1", 1), strings.Replace(later, "format: 2", "format: -1", 1),
		strings.Replace(later, "id: mon_later", "id: ../x", 1), strings.Replace(later, "name: later", `name: "a\nb"`, 1), strings.Replace(later, "kind: tcp", "kind: tcp, intervall_secs: 5", 1),
	} {
		if _, err := load(bad); err == nil {
			t.Errorf("accepted: %s", bad)
		}
	}
}

func BenchmarkTextOfAFailure(b *testing.B) {
	text := strings.Repeat("the database at https://db.example.com/x?y=z is down\n", 160)[:maxRead]
	b.ReportAllocs()
	for b.Loop() {
		if s := short(text, true); !utf8.ValidString(s) || s == "" {
			b.Fatal(s)
		}
	}
}

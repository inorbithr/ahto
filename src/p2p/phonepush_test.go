package p2p

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"google.golang.org/protobuf/proto"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

// apns stands in for Apple: an HTTP/2 TLS server that records each request.
type apns struct {
	srv    *httptest.Server
	mu     sync.Mutex
	got    []apnsReq
	status int
	reason string
	hold   chan struct{} // when set, a request waits on it
}

type apnsReq struct {
	path string
	hdr  http.Header
	body string
	h2   bool
}

func newAPNS(t *testing.T) *apns {
	t.Helper()
	a := &apns{status: 200}
	a.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		a.mu.Lock()
		a.got = append(a.got, apnsReq{r.URL.Path, r.Header.Clone(), string(b), r.ProtoMajor == 2})
		st, reason, hold := a.status, a.reason, a.hold
		a.mu.Unlock()
		if hold != nil {
			<-hold
		}
		w.WriteHeader(st)
		if reason != "" {
			_, _ = w.Write([]byte(`{"reason":"` + reason + `"}`))
		}
	}))
	a.srv.EnableHTTP2 = true
	a.srv.StartTLS()
	t.Cleanup(a.srv.Close)
	return a
}

func (a *apns) requests() []apnsReq {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]apnsReq(nil), a.got...)
}

func (a *apns) wait(t *testing.T, n int) []apnsReq {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if r := a.requests(); len(r) >= n {
			return r
		}
	}
	t.Fatalf("wanted %d APNs requests, got %d", n, len(a.requests()))
	return nil
}

func testPushSender(t *testing.T, a *apns) (*PushSender, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p := newPushSender(key, "KEYID12345", "TEAMID6789", "app.example.test", a.srv.Client())
	p.hosts = map[string]string{pushEnvProd: a.srv.URL, pushEnvDev: a.srv.URL}
	t.Cleanup(p.Close)
	return p, key
}

func pushHub(t *testing.T, p *PushSender, path string) *PhoneHub {
	t.Helper()
	h := NewPhoneHub("acme", "gw")
	h.SetPush(p, path)
	return h
}

func tokenFrame(token []byte, env string) []byte {
	b, _ := proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_PushToken{PushToken: &p2pv1.PhonePushToken{Token: token, Environment: env}}})
	return b
}

func sendToken(t *testing.T, h *PhoneHub, peer string, token []byte, env string) {
	t.Helper()
	c := mustAttach(t, h, peer)
	h.HandleFrame(c, tokenFrame(token, env), 0)
	h.Detach(c)
}

func ask(id string) *p2pv1.PublishItemsRequest {
	return &p2pv1.PublishItemsRequest{Upserts: []*p2pv1.PhoneItem{{Id: id, Title: "SECRET TITLE", Line: "SECRET LINE", Project: "SECRET PROJECT"}}, PairedPeers: []string{"p1", "p2"}}
}

func TestPhonePushOfflineSendsGenericAlert(t *testing.T) {
	a := newAPNS(t)
	p, _ := testPushSender(t, a)
	h := pushHub(t, p, "")
	publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"p1", "p2"}})
	sendToken(t, h, "p1", []byte{0xab, 0xcd, 0x01}, pushEnvProd)
	publish(t, h, ask("a1"))
	r := a.wait(t, 1)[0]
	if r.path != "/3/device/abcd01" || !r.h2 {
		t.Fatalf("path %q h2 %v", r.path, r.h2)
	}
	for k, want := range map[string]string{"Apns-Push-Type": "alert", "Apns-Topic": "app.example.test", "Apns-Priority": "10", "Apns-Collapse-Id": "ahto-ask"} {
		if got := r.hdr.Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if r.body != `{"aps":{"alert":{"body":"Ahto: a question is waiting"},"sound":"default","interruption-level":"time-sensitive"}}` {
		t.Fatalf("body = %s", r.body)
	}
	var pl struct {
		Aps struct {
			Alert map[string]string `json:"alert"`
			Sound string            `json:"sound"`
			Level string            `json:"interruption-level"`
		} `json:"aps"`
	}
	if json.Unmarshal([]byte(r.body), &pl) != nil || len(pl.Aps.Alert) != 1 || pl.Aps.Alert["body"] != PushText || pl.Aps.Sound != "default" || pl.Aps.Level != "time-sensitive" {
		t.Fatalf("payload = %+v", pl)
	}
	for _, leak := range []string{"SECRET", "a1", "p1", "acme"} {
		if strings.Contains(r.body, leak) {
			t.Fatalf("body leaks %q", leak)
		}
	}
	if len(a.requests()) != 1 { // p2 has no token
		t.Fatalf("requests = %d", len(a.requests()))
	}
}

func TestPhonePushNotWhenConnected(t *testing.T) {
	a := newAPNS(t)
	p, _ := testPushSender(t, a)
	h := pushHub(t, p, "")
	publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"p1", "p2"}})
	sendToken(t, h, "p1", []byte{1}, pushEnvProd)
	c := mustAttach(t, h, "p1")
	defer h.Detach(c)
	publish(t, h, ask("a1"))
	time.Sleep(100 * time.Millisecond)
	if n := len(a.requests()); n != 0 {
		t.Fatalf("pushed %d times to a connected phone", n)
	}
}

func TestPhonePushJWT(t *testing.T) {
	a := newAPNS(t)
	p, key := testPushSender(t, a)
	now := time.Unix(1_800_000_000, 0)
	p.now = func() time.Time { return now }
	h := pushHub(t, p, "")
	publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"p1"}})
	sendToken(t, h, "p1", []byte{1}, pushEnvDev)
	publish(t, h, ask("a1"))
	auth := a.wait(t, 1)[0].hdr.Get("Authorization")
	tok, ok := strings.CutPrefix(auth, "bearer ")
	if !ok {
		t.Fatalf("authorization = %q", auth)
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("jwt = %q", tok)
	}
	var hdr struct{ Alg, Kid string }
	var clm struct {
		Iss string
		Iat int64
	}
	dec := func(s string, v any) {
		b, err := base64.RawURLEncoding.DecodeString(s)
		if err != nil || json.Unmarshal(b, v) != nil {
			t.Fatal("bad jwt part")
		}
	}
	dec(parts[0], &hdr)
	dec(parts[1], &clm)
	if hdr.Alg != "ES256" || hdr.Kid != "KEYID12345" || clm.Iss != "TEAMID6789" || clm.Iat != now.Unix() {
		t.Fatalf("header %+v claims %+v", hdr, clm)
	}
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if len(sig) != 64 || !ecdsa.Verify(&key.PublicKey, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("the signature does not verify with the key")
	}
	// Cached for 50 minutes, made again after.
	a1, _ := p.token(now.Add(49 * time.Minute))
	a2, _ := p.token(now.Add(51 * time.Minute))
	if a1 != tok || a2 == tok {
		t.Fatal("the provider token is not cached for 50 minutes and then renewed")
	}
}

func TestPhonePushRateLimit(t *testing.T) {
	a := newAPNS(t)
	p, _ := testPushSender(t, a)
	now := time.Unix(1_800_000_000, 0)
	p.now = func() time.Time { return now }
	h := pushHub(t, p, "")
	publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"p1"}})
	sendToken(t, h, "p1", []byte{1}, pushEnvProd)
	publish(t, h, ask("a1"))
	a.wait(t, 1)
	now = now.Add(30 * time.Second)
	publish(t, h, ask("a2"))
	time.Sleep(100 * time.Millisecond)
	if n := len(a.requests()); n != 1 {
		t.Fatalf("a second push within 60 s: %d requests", n)
	}
	now = now.Add(31 * time.Second)
	publish(t, h, ask("a3"))
	a.wait(t, 2)
}

func TestPhonePushGoneTokenIsDropped(t *testing.T) {
	for name, c := range map[string]struct {
		status int
		reason string
	}{"410": {410, "Unregistered"}, "BadDeviceToken": {400, "BadDeviceToken"}} {
		t.Run(name, func(t *testing.T) {
			a := newAPNS(t)
			a.status, a.reason = c.status, c.reason
			p, _ := testPushSender(t, a)
			path := filepath.Join(t.TempDir(), "tok.json")
			h := pushHub(t, p, path)
			publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"p1"}})
			sendToken(t, h, "p1", []byte{1}, pushEnvProd)
			publish(t, h, ask("a1"))
			a.wait(t, 1)
			for end := time.Now().Add(5 * time.Second); h.push.Load().tokens.has("p1") && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			}
			if h.push.Load().tokens.has("p1") {
				t.Fatal("the token was kept")
			}
			if b, _ := os.ReadFile(path); strings.Contains(string(b), "01") && strings.Contains(string(b), "token") {
				t.Fatalf("the file still holds it: %s", b)
			}
		})
	}
}

func TestPhonePushTokenSurvivesRestartAndUnpair(t *testing.T) {
	a := newAPNS(t)
	p, _ := testPushSender(t, a)
	path := filepath.Join(t.TempDir(), "tok.json")
	h := pushHub(t, p, path)
	publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"p1", "p2"}})
	sendToken(t, h, "p1", []byte{1, 2}, pushEnvProd)
	sendToken(t, h, "p1", []byte{3, 4}, pushEnvProd) // replaces
	sendToken(t, h, "p2", []byte{9}, pushEnvDev)
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("store %v %v", fi, err)
	}
	h2 := pushHub(t, p, path) // a restart
	if got := h2.push.Load().tokens.m["p1"]; got.Token != "0304" || got.Env != pushEnvProd {
		t.Fatalf("after restart p1 = %+v", got)
	}
	publish(t, h2, &p2pv1.PublishItemsRequest{PairedPeers: []string{"p1"}}) // p2 unpaired
	if h2.push.Load().tokens.has("p2") || !h2.push.Load().tokens.has("p1") {
		t.Fatal("unpairing p2 must drop its token only")
	}
	h3 := pushHub(t, p, path)
	if h3.push.Load().tokens.has("p2") {
		t.Fatal("the dropped token came back")
	}
}

func TestPhonePushRefusesBadToken(t *testing.T) {
	a := newAPNS(t)
	p, _ := testPushSender(t, a)
	h := pushHub(t, p, "")
	publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"p1"}})
	for _, c := range []struct {
		tok []byte
		env string
	}{{nil, pushEnvProd}, {make([]byte, 101), pushEnvProd}, {[]byte{1}, "staging"}, {[]byte{1}, ""}} {
		sendToken(t, h, "p1", c.tok, c.env)
		if h.push.Load().tokens.has("p1") {
			t.Fatalf("stored %d bytes for %q", len(c.tok), c.env)
		}
	}
	sendToken(t, h, "p1", make([]byte, 100), pushEnvProd)
	if !h.push.Load().tokens.has("p1") {
		t.Fatal("a 100 byte token is allowed")
	}
}

func TestPhonePushFullQueueDropsWithoutBlocking(t *testing.T) {
	a := newAPNS(t)
	a.hold = make(chan struct{})
	p, _ := testPushSender(t, a)
	h := pushHub(t, p, "")
	var peers []string
	for i := range 40 {
		peers = append(peers, "phone"+string(rune('A'+i/26))+string(rune('a'+i%26)))
	}
	publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: peers})
	for _, peer := range peers {
		sendToken(t, h, peer, []byte{1}, pushEnvProd)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		// Fill the queue past its bound with the worker stuck on the first request.
		for range pushQueue + 10 {
			p.enqueue(pushJob{tokens: h.push.Load().tokens, peer: peers[0], tok: pushToken{Token: "01", Env: pushEnvProd}})
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("enqueue blocked on a full queue")
	}
	if p.Dropped() < 9 {
		t.Fatalf("dropped = %d", p.Dropped())
	}
	close(a.hold)
}

func TestPhonePushOffByDefaultStoresNothing(t *testing.T) {
	h := NewPhoneHub("acme", "gw")
	publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"p1"}})
	sendToken(t, h, "p1", []byte{1}, pushEnvProd) // no push state: ignored
	if h.push.Load() != nil {
		t.Fatal("push state without SetPush")
	}
}

func TestNewPushSenderKeyErrors(t *testing.T) {
	dir := t.TempDir()
	s := Settings{Dir: dir}
	s.Phone.Push = PushSettings{Enabled: true, KeyFile: "missing.p8", KeyID: "K", TeamID: "T", Topic: "t"}
	if _, err := NewPushSender(s); err == nil || !strings.Contains(err.Error(), "missing.p8") {
		t.Fatalf("err = %v", err)
	}
	s.Phone.Push.Topic = ""
	if _, err := NewPushSender(s); err == nil {
		t.Fatal("a missing field must fail")
	}
	// A readable key works, and an unreadable body never appears in the error.
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	good := filepath.Join(dir, "k.p8")
	if err := os.WriteFile(good, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	s.Phone.Push = PushSettings{Enabled: true, KeyFile: "k.p8", KeyID: "K", TeamID: "T", Topic: "t"}
	p, err := NewPushSender(s)
	if err != nil {
		t.Fatal(err)
	}
	p.Close()
	bad := filepath.Join(dir, "bad.p8")
	_ = os.WriteFile(bad, []byte("TOPSECRETBYTES"), 0o600)
	s.Phone.Push.KeyFile = bad
	if _, err := NewPushSender(s); err == nil || strings.Contains(err.Error(), "TOPSECRET") {
		t.Fatalf("err = %v", err)
	}
}

// A phone dials the real stream and sends its token: the Mac's store holds it for that peer.
func TestPhoneStreamSendPushToken(t *testing.T) {
	a := newAPNS(t)
	p, _ := testPushSender(t, a)
	r := newPhoneRig(t)
	r.hub.SetPush(p, "")
	s := r.mustDial(t, 0)
	for _, bad := range []*p2pv1.PhonePushToken{{Environment: pushEnvProd}, {Token: make([]byte, 101), Environment: pushEnvProd}, {Token: []byte{1}, Environment: "staging"}} {
		if err := s.SendPushToken(bad); err == nil {
			t.Fatalf("accepted %d bytes for %q", len(bad.GetToken()), bad.GetEnvironment())
		}
	}
	if r.hub.push.Load().tokens.has(r.kid.ID().String()) {
		t.Fatal("an invalid token was sent")
	}
	if err := s.SendPushToken(&p2pv1.PhonePushToken{Token: []byte{0xde, 0xad}, Environment: pushEnvDev}); err != nil {
		t.Fatal(err)
	}
	tk := r.hub.push.Load().tokens
	for end := time.Now().Add(5 * time.Second); !tk.has(r.kid.ID().String()) && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
	}
	tk.mu.Lock()
	got := tk.m[r.kid.ID().String()]
	tk.mu.Unlock()
	if got.Token != "dead" || got.Env != pushEnvDev {
		t.Fatalf("stored %+v", got)
	}
}

func TestPhonePushWrongTopicKeepsToken(t *testing.T) {
	a := newAPNS(t)
	a.status, a.reason = 400, "DeviceTokenNotForTopic"
	p, _ := testPushSender(t, a)
	var buf syncBuf
	old := log.Logger
	log.Logger = zerolog.New(&buf)
	t.Cleanup(func() { log.Logger = old })
	h := pushHub(t, p, "")
	publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"p1"}})
	sendToken(t, h, "p1", []byte{0xab, 0xcd}, pushEnvProd)
	publish(t, h, ask("a1"))
	a.wait(t, 1)
	for end := time.Now().Add(5 * time.Second); !strings.Contains(buf.String(), "not for this topic") && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
	}
	if !strings.Contains(buf.String(), "app.example.test") || !h.push.Load().tokens.has("p1") {
		t.Fatalf("the token must stay and the topic be logged: %s", buf.String())
	}
	if strings.Contains(buf.String(), "abcd") {
		t.Fatal("the token was logged")
	}
}

type syncBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// A timeout, a 5xx and a network error never put the token in the log.
func TestPhonePushNeverLogsToken(t *testing.T) {
	for name, mode := range map[string]string{"5xx": "5xx", "timeout": "timeout", "network": "network"} {
		t.Run(name, func(t *testing.T) {
			a := newAPNS(t)
			p, _ := testPushSender(t, a)
			switch mode {
			case "5xx":
				a.status, a.reason = 503, "ServiceUnavailable"
			case "timeout":
				p.client = &http.Client{Transport: a.srv.Client().Transport, Timeout: 50 * time.Millisecond}
				a.hold = make(chan struct{})
				t.Cleanup(func() { close(a.hold) })
			case "network":
				a.srv.Close()
			}
			var buf syncBuf
			old := log.Logger
			log.Logger = zerolog.New(&buf)
			t.Cleanup(func() { log.Logger = old })
			h := pushHub(t, p, "")
			publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"p1"}})
			sendToken(t, h, "p1", []byte{0xfe, 0xed, 0xfa, 0xce}, pushEnvProd)
			publish(t, h, ask("a1"))
			for end := time.Now().Add(5 * time.Second); !strings.Contains(buf.String(), "phone push") && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			}
			if !strings.Contains(buf.String(), "phone push") {
				t.Fatal("nothing was logged")
			}
			if s := buf.String(); strings.Contains(s, "feedface") || strings.Contains(s, "/3/device") {
				t.Fatalf("the log holds the token or its URL: %s", s)
			}
			if !h.push.Load().tokens.has("p1") {
				t.Fatal("a transient failure dropped the token")
			}
		})
	}
}

// Close with a send in flight returns at once, and a later enqueue is a no-op.
func TestPhonePushCloseWithSendInFlight(t *testing.T) {
	a := newAPNS(t)
	a.hold = make(chan struct{})
	t.Cleanup(func() { close(a.hold) })
	p, _ := testPushSender(t, a)
	tk := newPushTokens("", p.now)
	tk.m["p1"] = pushToken{Token: "01", Env: pushEnvProd}
	tk.wake(p, []string{"p1"}, pushItem{})
	a.wait(t, 1) // the worker is inside the request
	done := make(chan struct{})
	go func() { p.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Close waited for the request")
	}
	before := p.Dropped()
	if p.enqueue(pushJob{tokens: tk, peer: "p1", tok: pushToken{Token: "01", Env: pushEnvProd}}) || p.Dropped() != before {
		t.Fatal("enqueue after Close must do nothing")
	}
}

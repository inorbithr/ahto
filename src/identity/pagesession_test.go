package identity

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/coder/websocket"
	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
)

// A page's session takes both parts of its secret, however a call carries them; a program's takes
// its one secret in the header. The second part is given once, in the answer that opens the session.
func TestPageSessionTakesBothParts(t *testing.T) {
	f := newFixture(t)
	owner := f.person(t, "owner", RoleAdmin, "")
	f.svc.Owner, _ = p2p.KeyV2(owner)
	g, gw := f.gateway(t)
	otc, err := f.mint(t, owner)
	if err != nil {
		t.Fatal(err)
	}
	in := send(t, http.MethodPost, gw+"/v1/identity/signin", `{"one_time_code":"`+otc+`"}`, gw, "")
	if in.code != http.StatusOK || len(in.cookie.Value) != 128 {
		t.Fatalf("a page's sign-in: %d, %d characters", in.code, len(in.cookie.Value))
	}
	first, second := in.cookie.Value[:64], in.cookie.Value[64:]
	port := gw[strings.LastIndex(gw, ":")+1:]
	own := protocol.SessionCookie + "_" + port
	if in.cookie.Name != own {
		t.Errorf("the cookie is %s, want %s", in.cookie.Name, own)
	}

	status := func(header ...string) int {
		t.Helper()
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, gw+"/v1/identity/session", nil)
		for i := 0; i < len(header); i += 2 {
			req.Header.Set(header[i], header[i+1])
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		var a map[string]any
		_ = json.NewDecoder(res.Body).Decode(&a)
		if b, _ := json.Marshal(a); strings.Contains(string(b), second) {
			t.Error("a later answer holds the second part")
		}
		return res.StatusCode
	}
	for _, c := range []struct {
		name   string
		header []string
		code   int
	}{
		{"both parts", []string{"Cookie", own + "=" + first, protocol.PageHeader, second}, 200},
		{"the cookie alone", []string{"Cookie", own + "=" + first}, 401},
		{"the cookie under a program's name", []string{"Cookie", protocol.SessionCookie + "=" + first}, 401},
		{"the first part as a program's secret", []string{protocol.SessionHeader, first}, 401},
		{"the first part twice", []string{"Cookie", own + "=" + first, protocol.PageHeader, first}, 401},
		{"both as a program's secret", []string{protocol.SessionHeader, first + second}, 401},
		{"the second part as a program's secret", []string{protocol.SessionHeader, second}, 401},
		{"the first part in both places", []string{protocol.SessionHeader, first, "Cookie", own + "=" + first, protocol.PageHeader, second}, 401},
	} {
		if got := status(c.header...); got != c.code {
			t.Errorf("%s: %d, want %d", c.name, got, c.code)
		}
	}
	srv := httptest.NewUnstartedServer(g.Router())
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)
	srv.Start()
	defer srv.Close()
	conn, err := grpc.NewClient(srv.Listener.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	program := f.session(t, owner)
	for secret, want := range map[string]bool{first: false, program: true} {
		_, err := identityv1.NewIdentityServiceClient(conn).GetSession(metadata.AppendToOutgoingContext(t.Context(), protocol.SessionHeader, secret), &identityv1.GetSessionRequest{})
		if (err == nil) != want {
			t.Errorf("over gRPC, a program's secret %t: %v", want, err)
		}
	}
	if got := status(protocol.SessionHeader, program); got != http.StatusOK {
		t.Errorf("a program's session: %d", got)
	}
	if got := status("Cookie", "theme=dark; "+protocol.SessionCookie+"="+program); got != http.StatusOK {
		t.Errorf("a program's session in the cookie that handed it over: %d", got)
	}
	if got := status("Cookie", protocol.SessionCookie+"="+program, "Origin", gw); got != http.StatusUnauthorized {
		t.Errorf("a program's cookie on a page: %d", got)
	}

	// A socket opened by a page: the cookie alone, or under any other name, is no session on it.
	socket := func(protocols []string, header ...string) string {
		t.Helper()
		h := http.Header{"Origin": {gw}}
		for i := 0; i < len(header); i += 2 {
			h.Set(header[i], header[i+1])
		}
		c, res, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(gw, "http")+"/ws", &websocket.DialOptions{HTTPHeader: h, Subprotocols: protocols}) //nolint:bodyclose // the library closes it
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.CloseNow() }()
		if got := res.Header.Get("Sec-Websocket-Protocol"); got != "ahto" {
			t.Errorf("the socket answered the subprotocol %q", got)
		}
		if err := c.Write(t.Context(), websocket.MessageText, []byte(`{"type":"call","id":"1","rpc":"identity.GetSession","body":{}}`)); err != nil {
			t.Fatal(err)
		}
		_, b, err := c.Read(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		var f protocol.Frame
		_ = json.Unmarshal(b, &f)
		return f.Type
	}
	cookie := []string{"Cookie", own + "=" + first}
	if got := socket([]string{"ahto", "ahto-page." + second}, cookie...); got != protocol.FrameData {
		t.Errorf("a socket with both parts: %s", got)
	}
	for name, got := range map[string]string{
		"the cookie alone":                     socket([]string{"ahto"}, cookie...),
		"the first part twice":                 socket([]string{"ahto", "ahto-page." + first}, cookie...),
		"the cookie under a program's name":    socket([]string{"ahto"}, "Cookie", protocol.SessionCookie+"="+first),
		"the first part as a program's secret": socket([]string{"ahto"}, protocol.SessionHeader, first),
		"the second part alone":                socket([]string{"ahto", "ahto-page." + second}),
	} {
		if got != protocol.FrameError {
			t.Errorf("a socket with %s: %s, want an error", name, got)
		}
	}

	// Signing in again on the session gives no new part.
	again, _, err := f.signIn(ctx(origin, sessionID(t, program)), owner, origin)
	if err != nil {
		t.Fatal(err)
	}
	if again.GetSession().GetPageSecret() != "" {
		t.Error("a sign-in on a live session answered a second part")
	}
}

// A browser's session from before pages had two parts ends at the start; a program's goes on, and
// so do both kinds from then on, also through a start.
func TestOnePartSessionsOfBrowsersEnd(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	now := newFixture(t).clock
	rec := func(id byte, client string) map[string]any {
		return map[string]any{"id": strings.Repeat(string("0123456789abcdef"[id]), 64), "person": "p", "credential": "0102", "client": client, "created": now.Unix(), "used": now.Unix()}
	}
	b, _ := json.Marshal([]map[string]any{rec(1, "Mozilla/5.0 (Macintosh)"), rec(2, "ahto-term"), rec(3, "")})
	if err := os.WriteFile(filepath.Join(dir, sessionFile), b, 0o600); err != nil {
		t.Fatal(err)
	}
	clients := func(st *store) string {
		var out []string
		for _, s := range *st.all.Load() {
			out = append(out, s.client)
		}
		return strings.Join(slices.Sorted(slices.Values(out)), ",")
	}
	st, err := openStore(root, now, personalIdle, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := clients(st); got != ",ahto-term" {
		t.Fatalf("live after the start: %q, want the two programs'", got)
	}
	page := testSession("page", now)
	page.client, page.parts = "Mozilla/5.0 (X11)", 2
	if err := st.add(page); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if st, err = openStore(root, now, personalIdle, 0); err != nil {
			t.Fatal(err)
		}
		if got := clients(st); got != ",Mozilla/5.0 (X11),ahto-term" {
			t.Fatalf("live after another start: %q", got)
		}
	}
}

// Only a POST opens a session: a browser sends one with its Origin, so a page is always known as one.
func TestNoGetOpensASession(t *testing.T) {
	f := newFixture(t)
	owner := f.person(t, "owner", RoleAdmin, "")
	f.svc.Owner, _ = p2p.KeyV2(owner)
	_, gw := f.gateway(t)
	otc, err := f.mint(t, owner)
	if err != nil {
		t.Fatal(err)
	}
	if r := send(t, http.MethodGet, gw+"/v1/identity/signin?one_time_code="+otc, "", "", ""); r.code == http.StatusOK || r.cookie != nil {
		t.Errorf("a sign-in by GET: %d", r.code)
	}
	opens := 0
	for _, rpc := range protocol.CatalogRpcs() {
		if rpc.Method.Parent().FullName() != service {
			continue
		}
		name := string(rpc.Method.Name())
		if !slices.Contains([]string{"VerifySignIn", "AcceptInvite", "BindDeviceKey"}, name) {
			continue
		}
		opens++
		rule, _ := proto.GetExtension(rpc.Method.Options(), annotations.E_Http).(*annotations.HttpRule)
		for _, r := range append([]*annotations.HttpRule{rule}, rule.GetAdditionalBindings()...) {
			if r.GetPost() == "" {
				t.Errorf("%s opens a session and is not only a POST", name)
			}
		}
	}
	if opens != 3 {
		t.Errorf("%d of the 3 rpcs that open a session found", opens)
	}
}

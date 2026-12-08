package decide

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	decidev1 "github.com/inorbithr/ahto/sdk/go/ahto/decide/v1"
)

// The hosted endpoint is alpha. This test pins the request and the answer shapes against
// a fake server, so a change on either side fails here and, in use, fails closed: a shape
// that is not the pinned one is ABORTED, a question with no answer is UNAVAILABLE, fields
// this version does not know are named in the log and ignored, and nothing is guessed.
func TestJevShapeIsPinned(t *testing.T) {
	const good = `{"model":"typesafe/jev-latest","answers":{
	 "kind":{"type":"choice","choice":"bug","confidence":0.8,"probabilities":{"bug":0.8,"feature":0.2}},
	 "risk":{"type":"score","score":1.2,"confidence":0.7,"probabilities":{"0":0.1,"1":0.7,"2":0.2}},
	 "urgent":{"type":"noul","noul":0.9}}}`
	var body, method, path, ctype string
	reply := good
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body, method, path, ctype = string(b), r.Method, r.URL.Path, r.Header.Get("Content-Type")
		_, _ = io.WriteString(w, reply)
	}))
	defer srv.Close()
	c := cfg("http://127.0.0.1:1")
	c.Jev.APIKey, c.Jev.BaseURL = "k", srv.URL
	s := NewServer(c, nil)
	s.providers[Jev].(*JevProvider).client = srv.Client()
	var warned []string
	s.SetWarn(func(m string) { warned = append(warned, m) })
	ask := func() (*decidev1.DecideResponse, error) { return decide(t, s, Jev, `{"a":1}`) }

	if _, err := ask(); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodPost || path != "/v3/alpha/decisions" || ctype != "application/json" {
		t.Errorf("request line: %s %s %s", method, path, ctype)
	}
	const wantBody = `{"model":"typesafe/jev-latest","state":{"a":1},"questions":{` +
		`"kind":{"type":"choice","instructions":"by the title","criteria":{"bug":"bug","feature":"feature"}},` +
		`"risk":{"type":"score","criteria":["low","mid","high"]},` +
		`"urgent":{"type":"noul"}}}`
	if body != wantBody {
		t.Errorf("request body changed:\n got %s\nwant %s", body, wantBody)
	}
	if len(warned) != 0 {
		t.Errorf("the pinned shape warned: %v", warned)
	}

	// Unknown fields are logged by name (never by value) and the answer still works.
	reply = strings.Replace(good, `"model":`, `"usage":{"tokens":9},"model":`, 1)
	reply = strings.Replace(reply, `"type":"noul"`, `"type":"noul","note":"secret value"`, 1)
	if _, err := ask(); err != nil {
		t.Fatal(err)
	}
	if len(warned) != 1 || !strings.Contains(warned[0], "usage") || !strings.Contains(warned[0], "answers.urgent.note") || strings.Contains(warned[0], "secret value") {
		t.Errorf("warned: %v", warned)
	}

	for name, c := range map[string]struct {
		reply string
		want  codes.Code
	}{
		"a number as text":      {strings.Replace(good, `"noul":0.9`, `"noul":"0.9"`, 1), codes.Aborted},
		"not an object":         {`[1,2]`, codes.Aborted},
		"not JSON":              {`<html>`, codes.Aborted},
		"a type renamed":        {strings.Replace(good, `"noul"`, `"yesno"`, 1), codes.Aborted},
		"the pick is missing":   {strings.Replace(good, `"noul":0.9`, `"other":0.9`, 1), codes.Aborted},
		"an unasked answer":     {strings.Replace(good, `"answers":{`, `"answers":{"extra":{"type":"noul","noul":0.5},`, 1), codes.Aborted},
		"a question unanswered": {`{"model":"m","answers":{"kind":{"type":"choice","choice":"bug"}}}`, codes.Unavailable},
		"no answers":            {`{"model":"m"}`, codes.Unavailable},
	} {
		reply = c.reply
		resp, err := ask()
		if status.Code(err) != c.want || resp != nil {
			t.Errorf("%s: %v %v", name, resp, err)
		}
		if err != nil && strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: the error echoes the answer: %v", name, err)
		}
	}
}

// A provider follows no redirect: the key stays on the host it was built for.
func TestProvidersFollowNoRedirect(t *testing.T) {
	asked := 0
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked++ }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	c := NewJev(srv.URL, "m", "key").client
	if err := postJSON(t.Context(), c, srv.URL, "key", map[string]string{}, &struct{}{}); err == nil || asked != 0 {
		t.Errorf("err %v, other host asked %d times", err, asked)
	}
}

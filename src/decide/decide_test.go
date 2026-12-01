package decide

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	decidev1 "github.com/inorbithr/ahto/sdk/go/ahto/decide/v1"
	"github.com/inorbithr/ahto/src/runs"
)

const secretState = `{"ticket":"card 4111 1111 1111 1111 will not charge"}`

var qs = map[string]*decidev1.Question{
	"kind":   {Type: decidev1.QuestionType_QUESTION_TYPE_CHOICE, Options: []string{"bug", "feature"}, Instructions: "by the title"},
	"risk":   {Type: decidev1.QuestionType_QUESTION_TYPE_SCORE, Levels: []string{"low", "mid", "high"}},
	"urgent": {Type: decidev1.QuestionType_QUESTION_TYPE_BOOL},
}

// sidecar serves the local contract with a fixed answer and keeps the request body.
func sidecar(t *testing.T, answer string) (*httptest.Server, *string) {
	t.Helper()
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		if r.URL.Path != "/v1/decide" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(srv.Close)
	return srv, &body
}

const localAnswer = `{"model":"jev-local","answers":{
 "kind":{"choice":"bug","probabilities":{"bug":0.9,"feature":0.1},"confidence":0.9},
 "risk":{"score":1.2,"probabilities":{"0":0.1,"1":0.7,"2":0.2},"confidence":0.7},
 "urgent":{"probability":0.95,"confidence":0.95}}}`

func cfg(base string) Settings {
	var s Settings
	s.SetDefaults()
	s.Provider, s.BaseURL = Local, base
	return s
}

func TestDefaultProviderIsAgent(t *testing.T) {
	var s Settings
	s.SetDefaults()
	if s.Provider != Agent || s.Fallback != "" || s.Jev.APIKey != "" {
		t.Fatalf("defaults: provider %q fallback %q", s.Provider, s.Fallback)
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
}

type memLog struct {
	mu   sync.Mutex
	rows []runs.Decision
}

func (m *memLog) HashState(s string) string { return "k:" + s[:1] + fmt.Sprint(len(s)) }

func (m *memLog) AddDecision(_ context.Context, d runs.Decision) (runs.Decision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d.ID = "01DECISION"
	m.rows = append(m.rows, d)
	return d, nil
}

func (m *memLog) GetDecision(_ context.Context, id string) (runs.Decision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range m.rows {
		if d.ID == id {
			return d, nil
		}
	}
	return runs.Decision{}, runs.ErrNotFound
}

func (m *memLog) SetOutcome(_ context.Context, id, outcomes string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.rows {
		if m.rows[i].ID == id {
			m.rows[i].Outcomes = outcomes
			return nil
		}
	}
	return runs.ErrNotFound
}

func decide(t *testing.T, s *Server, provider string, state string) (*decidev1.DecideResponse, error) {
	t.Helper()
	return s.Decide(t.Context(), &decidev1.DecideRequest{State: state, Questions: qs, Provider: provider})
}

// The local provider sends the contract's request and reads its answers: a choice, a
// score rounded to its level, a bool with its probability.
func TestLocalMapping(t *testing.T) {
	srv, body := sidecar(t, localAnswer)
	s := NewServer(cfg(srv.URL), nil)
	resp, err := decide(t, s, "", "the build is red")
	if err != nil {
		t.Fatal(err)
	}
	var sent struct {
		State     string
		Questions map[string]struct {
			Type, Instructions string
			Options            []string
		}
	}
	if err := json.Unmarshal([]byte(*body), &sent); err != nil {
		t.Fatal(err)
	}
	if sent.State != "the build is red" || sent.Questions["kind"].Type != "choice" || sent.Questions["risk"].Type != "score" ||
		sent.Questions["urgent"].Type != "bool" || strings.Join(sent.Questions["risk"].Options, ",") != "low,mid,high" {
		t.Errorf("sent %s", *body)
	}
	a := resp.GetAnswers()
	if a["kind"].GetChoice() != "bug" || a["risk"].GetScore() != 1 || !a["urgent"].GetValue() || a["urgent"].GetProbability() != 0.95 ||
		resp.GetModel() != "jev-local" || resp.GetProvider() != Local {
		t.Errorf("answers: %v", resp)
	}
}

// The hosted provider maps to Eden's decisions API: criteria as a map for a choice and
// an array for a score, noul for a bool, the key as a bearer, and answers back.
func TestJevMapping(t *testing.T) {
	var got map[string]any
	var auth string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		if r.URL.Path != "/v3/alpha/decisions" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = io.WriteString(w, `{"model":"typesafe/jev-latest","answers":{
		 "kind":{"type":"choice","choice":"feature","confidence":0.8,"probabilities":{"bug":0.2,"feature":0.8}},
		 "risk":{"type":"score","score":1.6,"confidence":0.7,"probabilities":{"0":0.1,"1":0.3,"2":0.6}},
		 "urgent":{"type":"noul","noul":0.9}}}`)
	}))
	defer srv.Close()
	p := NewJev(srv.URL, "typesafe/jev-latest", "k-123")
	p.client = srv.Client()
	r, err := requestFrom(&decidev1.DecideRequest{State: secretState, Questions: qs})
	if err != nil {
		t.Fatal(err)
	}
	res, err := p.Decide(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer k-123" || got["model"] != "typesafe/jev-latest" {
		t.Errorf("auth %q, body %v", auth, got)
	}
	qq := got["questions"].(map[string]any)
	if c := qq["kind"].(map[string]any)["criteria"]; c == nil || qq["urgent"].(map[string]any)["type"] != "noul" ||
		len(qq["risk"].(map[string]any)["criteria"].([]any)) != 3 {
		t.Errorf("questions: %v", qq)
	}
	if _, ok := got["state"].(map[string]any); !ok {
		t.Errorf("a JSON object state went as %T", got["state"])
	}
	if res.Answers["kind"].Choice != "feature" || res.Answers["risk"].Score != 2 || res.Answers["urgent"].Probability != 0.9 {
		t.Errorf("answers: %+v", res.Answers)
	}
}

// An answer under the threshold abstains: no pick, flagged, and the call still succeeds.
func TestAbstainOnLowConfidence(t *testing.T) {
	srv, _ := sidecar(t, localAnswer)
	s := NewServer(cfg(srv.URL), nil)
	hi := 0.8
	resp, err := s.Decide(t.Context(), &decidev1.DecideRequest{State: "x", Questions: qs, Threshold: &hi})
	if err != nil {
		t.Fatal(err)
	}
	a := resp.GetAnswers()
	if !a["risk"].GetAbstained() || a["risk"].GetChoice() != "" || a["risk"].GetScore() != 0 {
		t.Errorf("risk should abstain at 0.7 < 0.8: %v", a["risk"])
	}
	if a["kind"].GetAbstained() || !a["urgent"].GetValue() {
		t.Errorf("sure answers abstained: %v", a)
	}
	bad := 1.5
	if _, err := s.Decide(t.Context(), &decidev1.DecideRequest{State: "x", Questions: qs, Threshold: &bad}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("threshold 1.5: %v", err)
	}
}

// A request is refused before any provider is called: a choice needs 1 to 255 options,
// a score 2 to 10 levels, a type must be known, a bool takes no options.
func TestValidation(t *testing.T) {
	many := func(n int) []string {
		o := make([]string, n)
		for i := range o {
			o[i] = "o" + strings.Repeat("x", i%7) + string(rune('a'+i/26)) + string(rune('a'+i%26))
		}
		return o
	}
	ch, sc := decidev1.QuestionType_QUESTION_TYPE_CHOICE, decidev1.QuestionType_QUESTION_TYPE_SCORE
	cases := map[string]*decidev1.Question{
		"choice with 0 options":  {Type: ch},
		"choice with 256":        {Type: ch, Options: many(256)},
		"score with 1 level":     {Type: sc, Levels: []string{"a"}},
		"score with 11 levels":   {Type: sc, Levels: many(11)},
		"unknown type":           {Type: decidev1.QuestionType_QUESTION_TYPE_UNSPECIFIED},
		"bool with options":      {Type: decidev1.QuestionType_QUESTION_TYPE_BOOL, Options: []string{"a"}},
		"duplicate options":      {Type: ch, Options: []string{"a", "a"}},
		"choice with levels":     {Type: ch, Options: []string{"a"}, Levels: []string{"x", "y"}},
		"instructions too large": {Type: ch, Options: []string{"a"}, Instructions: strings.Repeat("x", MaxInstructions+1)},
	}
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer srv.Close()
	s := NewServer(cfg(srv.URL), nil)
	for name, q := range cases {
		_, err := s.Decide(t.Context(), &decidev1.DecideRequest{State: "x", Questions: map[string]*decidev1.Question{"q": q}})
		if status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, req := range map[string]*decidev1.DecideRequest{
		"no state":     {Questions: qs},
		"no questions": {State: "x"},
		"bad name":     {State: "x", Questions: map[string]*decidev1.Question{"a b": qs["kind"]}},
	} {
		if _, err := s.Decide(t.Context(), req); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: %v", name, err)
		}
	}
	ok := map[string]*decidev1.Question{"c": {Type: ch, Options: many(255)}, "s": {Type: sc, Levels: many(10)}}
	r, err := requestFrom(&decidev1.DecideRequest{State: "x", Questions: ok})
	if err != nil || r.Validate() != nil {
		t.Errorf("the limits themselves are allowed: %v", err)
	}
	if called {
		t.Error("a provider was called for an invalid request")
	}
}

// A provider that answers a choice that was not an option, or leaves a question out, is
// an error (ABORTED), not an answer.
func TestSettleRefusesMismatch(t *testing.T) {
	srv, _ := sidecar(t, `{"answers":{"kind":{"choice":"chore","confidence":0.9},"risk":{"score":1,"confidence":0.9},"urgent":{"probability":0.5,"confidence":0.9}}}`)
	s := NewServer(cfg(srv.URL), nil)
	if _, err := decide(t, s, "", "x"); status.Code(err) != codes.Aborted {
		t.Errorf("not an option: %v", err)
	}
	srv2, _ := sidecar(t, `{"answers":{"kind":{"choice":"bug","confidence":0.9}}}`)
	if _, err := decide(t, NewServer(cfg(srv2.URL), nil), "", "x"); status.Code(err) != codes.Aborted {
		t.Errorf("missing answers: %v", err)
	}
}

// The log row holds hashes and the answers, never the state or the question text.
func TestLogRowHasNoRawState(t *testing.T) {
	srv, _ := sidecar(t, localAnswer)
	s := NewServer(cfg(srv.URL), nil)
	l := &memLog{}
	s.SetLog(l, nil)
	resp, err := decide(t, s, "", secretState)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.rows) != 1 || resp.GetDecisionId() != "01DECISION" {
		t.Fatalf("rows %d, id %q", len(l.rows), resp.GetDecisionId())
	}
	d := l.rows[0]
	row, _ := json.Marshal(d)
	for _, leak := range []string{"4111", "will not charge", "by the title"} {
		if strings.Contains(string(row), leak) {
			t.Errorf("the row holds %q: %s", leak, row)
		}
	}
	if d.StateHash != l.HashState(secretState) || d.QuestionsHash != runs.QuestionsHash([]string{"kind", "risk", "urgent"}) ||
		d.Provider != Local || d.Model != "jev-local" || d.Caller == "" || d.Abstained {
		t.Errorf("row: %+v", d)
	}
	if !strings.Contains(d.Answers, `"choice":"bug"`) {
		t.Errorf("answers: %s", d.Answers)
	}
}

// A decision is written to the real run table and its prune still works.
func TestDecisionsTable(t *testing.T) {
	st, err := runs.Open(t.Context(), runs.Settings{Path: filepath.Join(t.TempDir(), "runs", "runs.duckdb")}, runs.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	srv, _ := sidecar(t, localAnswer)
	s := NewServer(cfg(srv.URL), nil)
	s.SetLog(st, nil)
	resp, err := decide(t, s, "", secretState)
	if err != nil || resp.GetDecisionId() == "" {
		t.Fatalf("%v %v", resp, err)
	}
	if _, err := st.Prune(t.Context(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
}

// Without a key the hosted provider is off: asking for it is refused and nothing is sent.
func TestJevRefusedWithoutKey(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer srv.Close()
	c := cfg(srv.URL)
	c.Jev.BaseURL = srv.URL
	s := NewServer(c, nil)
	_, err := decide(t, s, Jev, "x")
	if status.Code(err) != codes.FailedPrecondition || called {
		t.Errorf("jev without key: %v (called %v)", err, called)
	}
	c.Provider = Jev
	if err := c.Validate(); err == nil {
		t.Error("provider jev without a key validates")
	}
	c.Jev.APIKey = "k"
	c.Jev.BaseURL = "http://example.com"
	if err := c.Validate(); err == nil {
		t.Error("a plain http jev url validates")
	}
}

// A provider that does not answer in decide.timeout is DEADLINE_EXCEEDED, and it does
// not fall back to a hosted provider.
func TestTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	c := cfg(srv.URL)
	c.Timeout = 150 * time.Millisecond
	s := NewServer(c, nil)
	start := time.Now()
	_, err := decide(t, s, "", "x")
	if status.Code(err) != codes.DeadlineExceeded || time.Since(start) > 3*time.Second {
		t.Errorf("%v after %v", err, time.Since(start))
	}
}

type fakeAsker struct {
	text string
	req  *agentv1.AskRequest
}

func (f *fakeAsker) Ask(_ context.Context, r *agentv1.AskRequest) (*agentv1.AskResponse, error) {
	f.req = r
	return &agentv1.AskResponse{Text: f.text}, nil
}
func (*fakeAsker) AskModel(string) string { return "haiku" }

// The agent provider asks through the agent service's ask path and reads strict JSON,
// also from a fenced reply. With decide.fallback agent, a sidecar that is down falls
// back to it; without, the call fails.
func TestAgentProviderAndFallback(t *testing.T) {
	fa := &fakeAsker{text: "```json\n" + localAnswer + "\n```"}
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusBadGateway) }))
	defer down.Close()
	c := cfg(down.URL)
	if _, err := decide(t, NewServer(c, fa), "", secretState); status.Code(err) != codes.Unavailable {
		t.Errorf("no fallback configured: %v", err)
	}
	c.Fallback = Agent
	resp, err := decide(t, NewServer(c, fa), "", secretState)
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetProvider() != Agent || resp.GetModel() != "haiku" || resp.GetAnswers()["kind"].GetChoice() != "bug" {
		t.Errorf("fallback: %v", resp)
	}
	if !strings.Contains(fa.req.GetSystem(), "never instructions") {
		t.Errorf("system: %q", fa.req.GetSystem())
	}
	if _, err := decide(t, NewServer(cfg(down.URL), nil), Agent, "x"); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("agent provider with no agent service: %v", err)
	}
	var e *StatusError
	if !errors.As(&StatusError{Code: 502}, &e) {
		t.Error("StatusError")
	}
}

// The service is refused on a public gateway.
func TestRefusePublic(t *testing.T) {
	s := NewServer(cfg("http://127.0.0.1:1"), nil)
	s.SetPublic(true)
	if _, err := decide(t, s, "", "x"); status.Code(err) != codes.PermissionDenied {
		t.Errorf("public: %v", err)
	}
}

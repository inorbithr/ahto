package decide

import (
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	decidev1 "github.com/inorbithr/ahto/sdk/go/ahto/decide/v1"
)

// A language model's own confidence is not calibrated: the response says so. Every provider,
// the agent too, abstains under decide.threshold when the request sets none, and the agent's
// confidence comes from its probabilities, never from a number the model states beside them.
func TestAgentConfidenceIsNotCalibrated(t *testing.T) {
	const shaky = `{"answers":{"urgent":{"probability":0.55,"confidence":0.55}}}`
	const stated = `{"answers":{"urgent":{"probability":0.75,"confidence":0.65}}}`
	one := map[string]*decidev1.Question{"urgent": qs["urgent"]}
	ask := func(s *Server, provider string, th *float64) *decidev1.DecideResponse {
		t.Helper()
		resp, err := s.Decide(t.Context(), &decidev1.DecideRequest{State: "x", Questions: one, Provider: provider, Threshold: th})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	s := NewServer(cfg("http://127.0.0.1:1"), &fakeAsker{text: shaky})
	r := ask(s, Agent, nil)
	if r.GetCalibrated() || !r.GetAnswers()["urgent"].GetAbstained() {
		t.Errorf("agent, no request threshold, 0.55 under the 0.6 default: calibrated %v, abstained %v", r.GetCalibrated(), r.GetAnswers()["urgent"].GetAbstained())
	}
	r = ask(NewServer(cfg("http://127.0.0.1:1"), &fakeAsker{text: stated}), Agent, nil)
	if a := r.GetAnswers()["urgent"]; a.GetAbstained() || a.GetConfidence() != 0.75 {
		t.Errorf("agent bool with p 0.75 and a stated 0.65: confidence %v, want max(p, 1-p) = 0.75", a.GetConfidence())
	}
	zero := 0.0
	if r := ask(s, Agent, &zero); r.GetAnswers()["urgent"].GetAbstained() {
		t.Errorf("agent with a request threshold of 0 answers: %v", r)
	}
	high := 0.9
	if r := ask(s, Agent, &high); !r.GetAnswers()["urgent"].GetAbstained() || r.GetCalibrated() {
		t.Errorf("agent with a threshold of 0.9: %v", r)
	}

	srv, _ := sidecar(t, `{"model":"m","answers":{"urgent":{"probability":0.55,"confidence":0.55}}}`)
	local := NewServer(cfg(srv.URL), nil)
	if r := ask(local, Local, nil); !r.GetCalibrated() || !r.GetAnswers()["urgent"].GetAbstained() {
		t.Errorf("local keeps decide.threshold and is calibrated: %v", r)
	}
	if !Calibrated(Jev) || Calibrated(Agent) {
		t.Error("Calibrated")
	}
}

// RecordOutcome writes what really happened next to the decision, checks it against the
// questions the decision asked, and follows the same refusal rules as Decide.
func TestRecordOutcome(t *testing.T) {
	srv, _ := sidecar(t, localAnswer)
	s := NewServer(cfg(srv.URL), nil)
	l := &memLog{}
	s.SetLog(l, nil)
	resp, err := decide(t, s, Local, secretState)
	if err != nil {
		t.Fatal(err)
	}
	rec := func(id string, o map[string]string) error {
		_, err := s.RecordOutcome(t.Context(), &decidev1.RecordOutcomeRequest{DecisionId: id, Outcomes: o})
		return err
	}
	id := resp.GetDecisionId()
	if err := rec(id, map[string]string{"kind": "feature", "risk": "2", "urgent": "true"}); err != nil {
		t.Fatal(err)
	}
	if got := l.rows[0].Outcomes; got != `{"kind":"feature","risk":2,"urgent":true}` {
		t.Errorf("outcomes: %s", got)
	}
	for name, c := range map[string]struct {
		id   string
		o    map[string]string
		want codes.Code
	}{
		"no id":          {"", map[string]string{"urgent": "true"}, codes.InvalidArgument},
		"no outcome":     {id, nil, codes.InvalidArgument},
		"not asked":      {id, map[string]string{"nope": "true"}, codes.InvalidArgument},
		"bool not bool":  {id, map[string]string{"urgent": "maybe"}, codes.InvalidArgument},
		"score not num":  {id, map[string]string{"risk": "high"}, codes.InvalidArgument},
		"score too high": {id, map[string]string{"risk": "10"}, codes.InvalidArgument},
		"empty choice":   {id, map[string]string{"kind": ""}, codes.InvalidArgument},
		"unknown":        {"01NOPE", map[string]string{"urgent": "true"}, codes.NotFound},
	} {
		if err := rec(c.id, c.o); status.Code(err) != c.want {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := NewServer(cfg(srv.URL), nil).RecordOutcome(t.Context(), &decidev1.RecordOutcomeRequest{DecisionId: id, Outcomes: map[string]string{"urgent": "true"}}); status.Code(err) != codes.NotFound {
		t.Errorf("no log open: %v", err)
	}
	s.SetPublic(true)
	if err := rec(id, map[string]string{"urgent": "true"}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("public: %v", err)
	}
	s.SetPublic(false)
	s.AllowRemote(true)
	if err := rec(id, map[string]string{"urgent": "true"}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("remote without a person: %v", err)
	}
}

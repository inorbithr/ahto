package decide

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	decidev1 "github.com/inorbithr/ahto/sdk/go/ahto/decide/v1"
)

// fakeApprover is a person: it answers with replies, waits for ctx when block is set, and
// keeps what it was asked.
type fakeApprover struct {
	replies map[string]Reply
	block   bool
	asked   Request
}

func (f *fakeApprover) Ask(ctx context.Context, r Request) (map[string]Reply, error) {
	f.asked = r
	if f.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return f.replies, nil
}

func humanServer(a Approver, wait time.Duration) *Server {
	c := cfg("http://127.0.0.1:1")
	c.Human.Timeout = wait
	s := NewServer(c, nil)
	s.SetApprover(a)
	return s
}

// A person who says yes or no is the decision: every kind reads, confidence is 1, and the
// answer is not calibrated.
func TestHumanAnswers(t *testing.T) {
	for _, yes := range []bool{true, false} {
		f := &fakeApprover{replies: map[string]Reply{
			"kind": {Choice: "feature"}, "risk": {Score: 2}, "urgent": {Value: yes},
		}}
		resp, err := decide(t, humanServer(f, time.Minute), Human, "the build is red")
		if err != nil {
			t.Fatal(err)
		}
		a := resp.GetAnswers()
		if resp.GetProvider() != Human || resp.GetCalibrated() {
			t.Errorf("provider %q calibrated %v", resp.GetProvider(), resp.GetCalibrated())
		}
		if a["kind"].GetChoice() != "feature" || a["risk"].GetScore() != 2 || a["urgent"].GetValue() != yes || a["urgent"].GetAbstained() || a["urgent"].GetConfidence() != 1 {
			t.Errorf("yes=%v: %v", yes, a)
		}
		if f.asked.State != "the build is red" || len(f.asked.Questions) != 3 {
			t.Errorf("the person was asked %+v", f.asked)
		}
	}
	// A reply that is not one of the options is a mismatch, as for any provider, and a
	// question left unanswered or declined abstains.
	f := &fakeApprover{replies: map[string]Reply{"kind": {Choice: "chore"}, "risk": {Score: 0}, "urgent": {Value: true}}}
	if _, err := decide(t, humanServer(f, time.Minute), Human, "x"); status.Code(err) != codes.Aborted {
		t.Errorf("bad choice: %v", err)
	}
	f = &fakeApprover{replies: map[string]Reply{"kind": {Abstain: true}, "risk": {Score: 1}}}
	resp, err := decide(t, humanServer(f, time.Minute), Human, "x")
	if err != nil || !resp.GetAnswers()["kind"].GetAbstained() || !resp.GetAnswers()["urgent"].GetAbstained() || resp.GetAnswers()["risk"].GetAbstained() {
		t.Errorf("declined: %v %v", resp, err)
	}
}

// A person who does not answer in time abstains every question, even when the request
// sets threshold 0, and the call is not an error. A cancelled call is.
func TestHumanTimeoutAndCancel(t *testing.T) {
	zero := 0.0
	req := &decidev1.DecideRequest{State: "x", Questions: qs, Provider: Human, Threshold: &zero}
	s := humanServer(&fakeApprover{block: true}, 200*time.Millisecond)
	start := time.Now()
	resp, err := s.Decide(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	for n, a := range resp.GetAnswers() {
		if !a.GetAbstained() || a.GetChoice() != "" || a.GetValue() {
			t.Errorf("%s did not abstain: %v", n, a)
		}
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("waited %s", time.Since(start))
	}

	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)
	if _, err := humanServer(&fakeApprover{block: true}, time.Minute).Decide(ctx, req); status.Code(err) != codes.Canceled {
		t.Errorf("cancel: %v", err)
	}
}

// Public mode refuses a decision that names the human provider, and the person is never
// asked, exactly as it refuses the other providers.
func TestHumanRefusedPublic(t *testing.T) {
	f := &fakeApprover{replies: map[string]Reply{}}
	s := humanServer(f, time.Minute)
	s.SetPublic(true)
	for _, p := range []string{Human, Local, Agent, Jev} {
		if _, err := decide(t, s, p, "x"); status.Code(err) != codes.PermissionDenied {
			t.Errorf("public, provider %q: %v", p, err)
		}
	}
	if f.asked.State != "" {
		t.Error("a person was asked on a public gateway")
	}
	if _, err := decide(t, NewServer(cfg("http://127.0.0.1:1"), nil), Human, "x"); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("human with no approver: %v", err)
	}
}

// The command approver writes the request to the command and reads the reply from it.
func TestCommandApprover(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "ask.sh")
	in := filepath.Join(dir, "in.json")
	body := "#!/bin/sh\ncat > " + in + "\necho '{\"answers\":{\"kind\":{\"choice\":\"bug\"},\"risk\":{\"abstain\":true},\"urgent\":{\"value\":true}}}'\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	c := cfg("http://127.0.0.1:1")
	c.Human.Command = []string{script}
	resp, err := decide(t, NewServer(c, nil), Human, "the build is red")
	if err != nil {
		t.Fatal(err)
	}
	a := resp.GetAnswers()
	if a["kind"].GetChoice() != "bug" || !a["risk"].GetAbstained() || !a["urgent"].GetValue() {
		t.Errorf("answers: %v", a)
	}
	if b, _ := os.ReadFile(in); !strings.Contains(string(b), `"the build is red"`) {
		t.Errorf("the command read %q", b)
	}
	var bad Settings
	bad.SetDefaults()
	bad.Provider = Human
	if bad.Validate() == nil {
		t.Error("provider human with no command is valid")
	}
}

// A call that names agent then human asks the person only the questions the agent
// abstained on, and the person's reply is stored as the outcome of the agent's row.
func TestEscalateAgentToHuman(t *testing.T) {
	// The agent is sure of urgent (0.95) and unsure of the rest.
	const text = `{"answers":{"kind":{"choice":"bug","probabilities":{"bug":0.5,"feature":0.5}},"risk":{"score":1,"probabilities":{"1":0.4}},"urgent":{"probability":0.95}}}`
	f := &fakeApprover{replies: map[string]Reply{"kind": {Choice: "feature"}, "risk": {Score: 2}}}
	s := humanServer(f, time.Minute)
	s.providers[Agent] = NewAgent(&fakeAsker{text: text}, "default")
	l := &memLog{}
	s.SetLog(l, nil)

	resp, err := decide(t, s, Agent+","+Human, "the build is red")
	if err != nil {
		t.Fatal(err)
	}
	if _, asked := f.asked.Questions["urgent"]; len(f.asked.Questions) != 2 || asked {
		t.Errorf("the person was asked %v, want kind and risk only", f.asked.Questions)
	}
	a := resp.GetAnswers()
	if a["kind"].GetChoice() != "feature" || a["risk"].GetScore() != 2 || a["urgent"].GetAbstained() || !a["urgent"].GetValue() {
		t.Errorf("answers: %v", a)
	}
	if resp.GetProvider() != "agent,human" || resp.GetCalibrated() {
		t.Errorf("provider %q calibrated %v", resp.GetProvider(), resp.GetCalibrated())
	}
	// One row, the agent's, with the person's reply as its outcome.
	if len(l.rows) != 1 || l.rows[0].Provider != Agent || !l.rows[0].Abstained {
		t.Fatalf("rows: %+v", l.rows)
	}
	if got := l.rows[0].Outcomes; got != `{"kind":"feature","risk":2}` {
		t.Errorf("outcomes: %s", got)
	}

	// When the agent is sure of everything the person is never asked.
	f2 := &fakeApprover{}
	s2 := humanServer(f2, time.Minute)
	s2.providers[Agent] = NewAgent(&fakeAsker{text: localAnswer}, "default")
	if _, err := decide(t, s2, Agent+","+Human, "x"); err != nil || f2.asked.State != "" {
		t.Errorf("asked %q, err %v", f2.asked.State, err)
	}
	if _, err := decide(t, s2, Agent+","+Agent, "x"); status.Code(err) != codes.InvalidArgument {
		t.Errorf("twice: %v", err)
	}
	// Public mode refuses the whole order and never asks.
	s.SetPublic(true)
	f.asked = Request{}
	if _, err := decide(t, s, Agent+","+Human, "x"); status.Code(err) != codes.PermissionDenied || f.asked.State != "" {
		t.Errorf("public: %v", err)
	}
}

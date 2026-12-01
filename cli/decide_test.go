package cli

import (
	"context"
	"net"
	"strings"
	"testing"

	"google.golang.org/grpc"

	decidev1 "github.com/inorbithr/ahto/sdk/go/ahto/decide/v1"
)

// fakeDecide answers every question with its first option and keeps the request.
type fakeDecide struct {
	decidev1.UnimplementedDecideServiceServer
	req *decidev1.DecideRequest
}

func (f *fakeDecide) Decide(_ context.Context, req *decidev1.DecideRequest) (*decidev1.DecideResponse, error) {
	f.req = req
	out := &decidev1.DecideResponse{Answers: map[string]*decidev1.Answer{}, Provider: "local", Model: "m"}
	for name, q := range req.GetQuestions() {
		a := &decidev1.Answer{Confidence: 0.9}
		switch q.GetType() {
		case decidev1.QuestionType_QUESTION_TYPE_CHOICE:
			a.Choice = q.GetOptions()[0]
		case decidev1.QuestionType_QUESTION_TYPE_SCORE:
			a.Score = 1
		default:
			a.Value, a.Probability = true, 0.9
		}
		out.Answers[name] = a
	}
	return out, nil
}

// `ahto decide` builds the typed questions from its flags, reads the state from the
// argument, and prints one line per answer; a malformed question is refused before
// anything is sent.
func TestDecide(t *testing.T) {
	f := &fakeDecide{}
	lis, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := grpc.NewServer()
	decidev1.RegisterDecideServiceServer(s, f)
	go func() { _ = s.Serve(lis) }()
	t.Cleanup(s.Stop)
	addr := lis.Addr().String()

	out, err := runCLI(t, "", "decide", "--gateway", addr, "--choice", "kind=bug|feature", "--score", "risk=low|mid|high",
		"--bool", "urgent", "--instructions", "kind=pick by the title", "--threshold", "0.7", "the build is red")
	if err != nil {
		t.Fatal(err)
	}
	r := f.req
	if r.GetState() != "the build is red" || r.GetThreshold() != 0.7 || len(r.GetQuestions()) != 3 {
		t.Fatalf("request: %v", r)
	}
	if q := r.GetQuestions()["kind"]; strings.Join(q.GetOptions(), ",") != "bug,feature" || q.GetInstructions() != "pick by the title" {
		t.Errorf("choice question: %v", q)
	}
	if q := r.GetQuestions()["risk"]; strings.Join(q.GetLevels(), ",") != "low,mid,high" {
		t.Errorf("score question: %v", q)
	}
	for _, want := range []string{"bug", "mid (1)", "yes (0.90)", "0.90"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}

	f.req = nil
	for name, args := range map[string][]string{
		"choice without options":    {"--choice", "kind", "x"},
		"instructions for no asked": {"--instructions", "nope=x", "--bool", "a", "x"},
		"question given twice":      {"--bool", "a", "--bool", "a", "x"},
	} {
		if _, err := runCLI(t, "", append([]string{"decide", "--gateway", addr}, args...)...); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if f.req != nil {
		t.Errorf("a malformed question was sent: %v", f.req)
	}
}

package decide

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/sdk/go"
	decidev1 "github.com/inorbithr/ahto/sdk/go/ahto/decide/v1"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/runs"
)

// Name is the backend name of the decide service in the gateway.
const Name = "decide"

// Log is where a decision is recorded: the run table's decisions table (runs.Store).
type Log interface {
	AddDecision(ctx context.Context, d runs.Decision) (runs.Decision, error)
	// HashState is the keyed hash a state is named by in the table.
	HashState(state string) string
	GetDecision(ctx context.Context, id string) (runs.Decision, error)
	SetOutcome(ctx context.Context, id, outcomes string) error
}

// Server is the decide service (proto/ahto/decide/v1).
type Server struct {
	decidev1.UnimplementedDecideServiceServer

	cfg       Settings
	providers map[string]Provider
	// public is public mode, which refuses every call. remote is protocol.allow_remote:
	// it refuses a call with no signed-in person.
	public, remote atomic.Bool
	log            atomic.Pointer[Log]
	// onLogError is told when a decision could not be recorded.
	onLogError func(error)
}

// NewServer serves decisions with the providers cfg sets up. asker is the agent service;
// nil leaves the agent provider off. The hosted provider is on only with a key.
func NewServer(cfg Settings, asker Asker) *Server {
	s := &Server{cfg: cfg, providers: map[string]Provider{Local: NewLocal(cfg.BaseURL)}}
	if cfg.Jev.APIKey != "" {
		s.providers[Jev] = NewJev(cfg.Jev.BaseURL, cfg.Jev.Model, cfg.Jev.APIKey)
	}
	if asker != nil {
		s.providers[Agent] = NewAgent(asker, cfg.Agent.Name)
	}
	if len(cfg.Human.Command) > 0 {
		s.SetApprover(NewCommandApprover(cfg.Human.Command))
	}
	return s
}

// SetApprover turns the human provider on, asking a person through a.
func (s *Server) SetApprover(a Approver) { s.providers[Human] = NewHuman(a) }

// SetPublic turns public mode on or off.
func (s *Server) SetPublic(on bool) { s.public.Store(on) }

// AllowRemote says whether the gateway takes clients from other machines.
func (s *Server) AllowRemote(on bool) { s.remote.Store(on) }

// SetWarn sends w what a provider noticed but could work with: today, the fields the
// hosted provider answered that this version does not know (names only, never values).
func (s *Server) SetWarn(w func(string)) {
	if j, ok := s.providers[Jev].(*JevProvider); ok {
		j.warn = w
	}
}

// SetLog records every decision in l; nil records none. onError is told of a write that
// failed.
func (s *Server) SetLog(l Log, onError func(error)) {
	if l == nil {
		s.log.Store(nil)
		return
	}
	s.onLogError = onError
	s.log.Store(&l)
}

// Local is the service for the gateway.
func (s *Server) Local() (protocol.Local, error) {
	files, err := pb.Files()
	if err != nil {
		return protocol.Local{}, err
	}
	return protocol.Local{Name: Name, Desc: &decidev1.DecideService_ServiceDesc, Impl: s, Files: files}, nil
}

// Refuse says whether the service answers the call of ctx: the rule of the agent
// service, as a decision can send the state to a hosted model and spends the owner's key.
func (s *Server) Refuse(ctx context.Context) error {
	switch {
	case s.public.Load():
		return status.Error(codes.PermissionDenied, "decisions run on the owner's machine only; this gateway is public")
	case s.remote.Load() && protocol.FromGateway(ctx, protocol.MDPerson) == "":
		return status.Error(codes.PermissionDenied, "decisions need a signed-in admin while the gateway accepts remote clients (protocol.allow_remote); turn identity on")
	}
	return nil
}

// Decide answers the questions about the state.
func (s *Server) Decide(ctx context.Context, req *decidev1.DecideRequest) (*decidev1.DecideResponse, error) {
	if err := s.Refuse(ctx); err != nil {
		return nil, err
	}
	r, err := requestFrom(req)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if req.Threshold != nil && (req.GetThreshold() < 0 || req.GetThreshold() > 1) {
		return nil, status.Errorf(codes.InvalidArgument, "threshold %v is not between 0 and 1", req.GetThreshold())
	}
	name := req.GetProvider()
	if name == "" {
		name = s.cfg.Provider
	}
	chain, err := s.providerChain(name)
	if err != nil {
		return nil, err
	}

	start := time.Now()
	res, p, err := s.ask(ctx, chain[0], r)
	if err != nil {
		return nil, err
	}
	answers, err := Settle(r, res, s.threshold(req))
	if err != nil {
		return nil, status.Errorf(codes.Aborted, "%s: %v", p.Name(), err)
	}
	first := answers // what the first provider settled: this is the row the log keeps
	used, calibrated := []string{p.Name()}, Calibrated(p.Name())
	var human map[string]Answer // what a person answered after the model abstained
	for _, next := range chain[1:] {
		rest := abstainedOf(r, answers)
		if len(rest) == 0 {
			break
		}
		sub := Request{State: r.State, Questions: rest}
		nres, np, err := s.ask(ctx, next, sub)
		if err != nil {
			return nil, err
		}
		nans, err := Settle(sub, nres, s.threshold(req))
		if err != nil {
			return nil, status.Errorf(codes.Aborted, "%s: %v", np.Name(), err)
		}
		answers = maps.Clone(answers)
		if np.Name() == Human {
			human = map[string]Answer{}
		}
		for n, a := range nans {
			answers[n] = a
			if human != nil && !a.Abstained {
				human[n] = a
			}
		}
		used, calibrated = append(used, np.Name()), calibrated && Calibrated(np.Name())
	}
	latency := time.Since(start)

	resp := &decidev1.DecideResponse{
		Answers: answersPB(answers), Provider: strings.Join(used, ","), Model: res.Model, LatencyMs: latency.Milliseconds(),
		Calibrated: calibrated,
	}
	if l := s.log.Load(); l != nil {
		d, err := (*l).AddDecision(ctx, decisionRow((*l).HashState, r, caller(ctx), p.Name(), res.Model, latency, first))
		if err != nil && s.onLogError != nil {
			s.onLogError(err)
		}
		resp.DecisionId = d.ID
		if err == nil && len(human) > 0 {
			// The person's reply is what really happened for the questions the model
			// abstained on: store it as the outcome of the model's row.
			if err := s.linkOutcome(ctx, *l, d, r, human); err != nil && s.onLogError != nil {
				s.onLogError(err)
			}
		}
	}
	return resp, nil
}

// providerChain resolves a provider setting: one name, or an order such as "agent,human"
// (the first answers; each later one is asked only the questions the one before abstained).
func (s *Server) providerChain(name string) ([]Provider, error) {
	var out []Provider
	seen := map[string]bool{}
	for n := range strings.SplitSeq(name, ",") {
		n = strings.TrimSpace(n)
		if seen[n] {
			return nil, status.Errorf(codes.InvalidArgument, "provider %q is listed twice", n)
		}
		seen[n] = true
		p, err := s.provider(n)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// abstainedOf is the questions of r that answers abstained.
func abstainedOf(r Request, answers map[string]Answer) map[string]Question {
	rest := map[string]Question{}
	for n, a := range answers {
		if a.Abstained {
			rest[n] = r.Questions[n]
		}
	}
	return rest
}

// linkOutcome stores a person's answers as the outcomes of decision row d, through the
// same check and write RecordOutcome uses.
func (s *Server) linkOutcome(ctx context.Context, l Log, d runs.Decision, r Request, human map[string]Answer) error {
	o := make(map[string]string, len(human))
	for n, a := range human {
		switch r.Questions[n].Kind {
		case Score:
			o[n] = strconv.Itoa(a.Score)
		case Bool:
			o[n] = strconv.FormatBool(a.Value)
		default:
			o[n] = a.Choice
		}
	}
	js, err := outcomesJSON(d.Answers, o)
	if err != nil {
		return err
	}
	return l.SetOutcome(ctx, d.ID, js)
}

// Calibrated says whether the probabilities of the provider called name are calibrated:
// a decision model's are, a language model's own numbers (the agent provider) are not.
func Calibrated(name string) bool { return name != Agent && name != Human }

// threshold is where an answer abstains for req: the request's, else decide.threshold, for
// every provider. An agent's answer under it abstains too, so a caller who sets nothing
// never gets a coin toss that reads like a decision; calibrated says how far to trust the rest.
func (s *Server) threshold(req *decidev1.DecideRequest) float64 {
	if req.Threshold != nil {
		return req.GetThreshold()
	}
	return s.cfg.Threshold
}

// RecordOutcome records what really happened for a logged decision.
func (s *Server) RecordOutcome(ctx context.Context, req *decidev1.RecordOutcomeRequest) (*decidev1.RecordOutcomeResponse, error) {
	if err := s.Refuse(ctx); err != nil {
		return nil, err
	}
	if req.GetDecisionId() == "" || len(req.GetOutcomes()) == 0 {
		return nil, status.Error(codes.InvalidArgument, "an outcome needs a decision_id and at least one question's outcome")
	}
	l := s.log.Load()
	if l == nil {
		return nil, status.Error(codes.NotFound, "decisions are not logged on this gateway (the run table is not open)")
	}
	d, err := (*l).GetDecision(ctx, req.GetDecisionId())
	if errors.Is(err, runs.ErrNotFound) {
		return nil, status.Errorf(codes.NotFound, "no decision %q", req.GetDecisionId())
	}
	if err != nil {
		return nil, status.Error(codes.Internal, "the decision log could not be read")
	}
	js, err := outcomesJSON(d.Answers, req.GetOutcomes())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if err := (*l).SetOutcome(ctx, d.ID, js); err != nil {
		return nil, status.Error(codes.Internal, "the outcome could not be recorded")
	}
	return &decidev1.RecordOutcomeResponse{}, nil
}

// provider is the provider called name, or the error that says why it cannot be used.
func (s *Server) provider(name string) (Provider, error) {
	if p, ok := s.providers[name]; ok {
		return p, nil
	}
	switch name {
	case Jev:
		return nil, status.Error(codes.FailedPrecondition, "the hosted provider is off: set decide.jev.api_key (AHTO_DECIDE_JEV_API_KEY) to turn it on; the state leaves this machine")
	case Agent:
		return nil, status.Error(codes.FailedPrecondition, errNoAgent.Error())
	case Human:
		return nil, status.Error(codes.FailedPrecondition, "the human provider is off: set decide.human.command to a program that asks a person")
	}
	return nil, status.Errorf(codes.InvalidArgument, "provider %q: want local, jev, agent or human", name)
}

// ask calls p within the timeout. When the local sidecar cannot answer and
// decide.fallback is agent, it asks the agent provider, and returns the one that
// answered.
func (s *Server) ask(ctx context.Context, p Provider, r Request) (Result, Provider, error) {
	one := func(p Provider) (Result, error) {
		wait := s.cfg.Timeout
		if p.Name() == Human {
			wait = s.cfg.Human.Timeout // a person takes longer than a model; the provider abstains at the deadline
		}
		ctx, cancel := context.WithTimeout(ctx, wait)
		defer cancel()
		res, err := p.Decide(ctx, r)
		return res, s.statusOf(ctx, p, err)
	}
	res, err := one(p)
	if err == nil {
		return res, p, nil
	}
	if fb, ok := s.providers[Agent]; ok && p.Name() == Local && s.cfg.Fallback == Agent && ctx.Err() == nil && !isCancel(err) {
		if res, ferr := one(fb); ferr == nil {
			return res, fb, nil
		}
	}
	return Result{}, p, err
}

func isCancel(err error) bool { return status.Code(err) == codes.Canceled }

// statusOf gives a provider's error the status the caller sees. The message names the
// provider and the cause, never the state or a key.
func (s *Server) statusOf(ctx context.Context, p Provider, err error) error {
	if err == nil {
		return nil
	}
	var se *StatusError
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return status.Errorf(codes.DeadlineExceeded, "%s did not answer within decide.timeout (%s)", p.Name(), s.cfg.Timeout)
	case errors.Is(ctx.Err(), context.Canceled):
		return status.Error(codes.Canceled, "the call was cancelled")
	case errors.Is(err, ErrMismatch):
		return status.Errorf(codes.Aborted, "%s: %v", p.Name(), err)
	case errors.As(err, &se) && (se.Code == http.StatusUnauthorized || se.Code == http.StatusForbidden):
		return status.Errorf(codes.FailedPrecondition, "%s refused the key (HTTP %d)", p.Name(), se.Code)
	case status.Code(err) != codes.Unknown:
		return err // the agent service's own status
	}
	return status.Errorf(codes.Unavailable, "%s: %v", p.Name(), err)
}

// caller names who asked: the person the gateway signed in, else loopback.
func caller(ctx context.Context) string {
	if p := protocol.FromGateway(ctx, protocol.MDPerson); p != "" {
		return p
	}
	if protocol.FromGateway(ctx, protocol.MDLoopback) == "1" {
		return "loopback"
	}
	return "unknown"
}

// requestFrom reads the proto request and checks it.
func requestFrom(req *decidev1.DecideRequest) (Request, error) {
	r := Request{State: req.GetState(), Questions: make(map[string]Question, len(req.GetQuestions()))}
	for name, q := range req.GetQuestions() {
		k := Kind("")
		switch q.GetType() {
		case decidev1.QuestionType_QUESTION_TYPE_CHOICE:
			k = Choice
		case decidev1.QuestionType_QUESTION_TYPE_SCORE:
			k = Score
		case decidev1.QuestionType_QUESTION_TYPE_BOOL:
			k = Bool
		default:
			k = Kind(q.GetType().String()) // unknown: Validate names it
		}
		opts := q.GetOptions()
		if k == Score {
			if len(opts) > 0 {
				return Request{}, errors.New("question " + name + ": a score takes levels, not options")
			}
			opts = q.GetLevels()
		} else if len(q.GetLevels()) > 0 {
			return Request{}, errors.New("question " + name + ": only a score takes levels")
		}
		r.Questions[name] = Question{Kind: k, Instructions: q.GetInstructions(), Options: slices.Clone(opts)}
	}
	return r, r.Validate()
}

func answersPB(in map[string]Answer) map[string]*decidev1.Answer {
	out := make(map[string]*decidev1.Answer, len(in))
	for n, a := range in {
		out[n] = &decidev1.Answer{
			Choice: a.Choice, Score: int32(a.Score), Value: a.Value, Probability: a.Probability,
			Probabilities: a.Probabilities, Confidence: a.Confidence, Abstained: a.Abstained,
		}
	}
	return out
}

package decide

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// JevProvider asks TypeSafe Jev through Eden AI: POST /v3/alpha/decisions. The state
// leaves the machine, so it is used only when decide.jev.api_key is set. The endpoint is
// in alpha: this adapter is the one place that knows its shape.
type JevProvider struct {
	baseURL, model, key string
	client              *http.Client
}

// NewJev is the hosted provider. key is the Eden AI key.
func NewJev(baseURL, model, key string) *JevProvider {
	return &JevProvider{baseURL: strings.TrimRight(baseURL, "/"), model: model, key: key, client: &http.Client{CheckRedirect: noRedirect}}
}

// Name is Jev.
func (*JevProvider) Name() string { return Jev }

// Eden AI's question types: noul is its yes or no, answered with a probability.
const (
	edenChoice = "choice"
	edenScore  = "score"
	edenNoul   = "noul"
)

type edenQuestion struct {
	Type         string `json:"type"`
	Instructions string `json:"instructions,omitempty"`
	Criteria     any    `json:"criteria,omitempty"`
}

type edenRequest struct {
	Model     string                  `json:"model"`
	State     any                     `json:"state"`
	Questions map[string]edenQuestion `json:"questions"`
}

type edenAnswer struct {
	Type          string             `json:"type"`
	Choice        *string            `json:"choice"`
	Score         *float64           `json:"score"`
	Noul          *float64           `json:"noul"`
	Confidence    *float64           `json:"confidence"`
	Probabilities map[string]float64 `json:"probabilities"`
}

type edenResponse struct {
	Model   string                `json:"model"`
	Answers map[string]edenAnswer `json:"answers"`
}

func (p *JevProvider) request(r Request) edenRequest {
	e := edenRequest{Model: p.model, State: stateValue(r.State), Questions: make(map[string]edenQuestion, len(r.Questions))}
	for n, q := range r.Questions {
		eq := edenQuestion{Instructions: q.Instructions}
		switch q.Kind {
		case Choice:
			// Eden describes each option; an option is its own description.
			crit := make(map[string]string, len(q.Options))
			for _, o := range q.Options {
				crit[o] = o
			}
			eq.Type, eq.Criteria = edenChoice, crit
		case Score:
			eq.Type, eq.Criteria = edenScore, q.Options
		case Bool:
			eq.Type = edenNoul
		}
		e.Questions[n] = eq
	}
	return e
}

// stateValue sends a JSON object or array as JSON and anything else as text.
func stateValue(s string) any {
	if t := strings.TrimSpace(s); (strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[")) && json.Valid([]byte(t)) {
		return json.RawMessage(t)
	}
	return s
}

// Decide asks Eden AI.
func (p *JevProvider) Decide(ctx context.Context, r Request) (Result, error) {
	var e edenResponse
	if err := postJSON(ctx, p.client, p.baseURL+"/v3/alpha/decisions", p.key, p.request(r), &e); err != nil {
		return Result{}, err
	}
	// Eden's shapes map onto the wire of wire.go: a noul is the bool's probability, and a
	// score is the probability-weighted average position, which result rounds.
	w := wireResponse{Model: e.Model, Answers: make(map[string]wireAnswer, len(e.Answers))}
	for name, a := range e.Answers {
		q, ok := r.Questions[name]
		if !ok {
			return Result{}, fmt.Errorf("%w: an answer to %q, which was not asked", ErrMismatch, name)
		}
		want := map[Kind]string{Choice: edenChoice, Score: edenScore, Bool: edenNoul}[q.Kind]
		if a.Type != want {
			return Result{}, fmt.Errorf("%w: %q is a %s, answered as %q", ErrMismatch, name, q.Kind, a.Type)
		}
		wa := wireAnswer{Choice: a.Choice, Probabilities: a.Probabilities, Confidence: a.Confidence}
		switch q.Kind {
		case Score:
			wa.Score = a.Score
		case Bool:
			wa.Probability = a.Noul
		}
		w.Answers[name] = wa
	}
	res, err := w.result(r)
	if res.Model == "" {
		res.Model = p.model
	}
	return res, err
}

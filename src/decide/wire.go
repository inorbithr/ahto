package decide

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"

	"github.com/inorbithr/ahto/src/internal/redirect"
)

// maxBody bounds what a provider may answer with.
const maxBody = 1 << 20

// The wire of the local sidecar, and of the agent provider's reply:
//
//	request:  {"state": "...", "questions": {name: {"type": "choice"|"score"|"bool",
//	           "instructions": "...", "options": [...]}}}
//	response: {"answers": {name: {"choice"|"score"|"probability": ..., "probabilities": {...},
//	           "confidence": ...}}, "model": "..."}
//
// For a score, options are the levels, lowest first, and the answer's score is the
// position among them from 0 (a fraction is rounded); for a bool, probability is the
// probability of yes.
type wireQuestion struct {
	Type         Kind     `json:"type"`
	Instructions string   `json:"instructions"`
	Options      []string `json:"options,omitempty"`
}

type wireRequest struct {
	State     string                  `json:"state"`
	Questions map[string]wireQuestion `json:"questions"`
}

type wireAnswer struct {
	Choice        *string            `json:"choice"`
	Score         *float64           `json:"score"`
	Probability   *float64           `json:"probability"`
	Probabilities map[string]float64 `json:"probabilities"`
	Confidence    *float64           `json:"confidence"`
}

type wireResponse struct {
	Answers map[string]wireAnswer `json:"answers"`
	Model   string                `json:"model"`
}

func newWireRequest(r Request) wireRequest {
	w := wireRequest{State: r.State, Questions: make(map[string]wireQuestion, len(r.Questions))}
	for n, q := range r.Questions {
		w.Questions[n] = wireQuestion{Type: q.Kind, Instructions: q.Instructions, Options: q.Options}
	}
	return w
}

// result reads a response against the questions of r: the field each kind needs must be
// there. What the values may be is Settle's to check.
func (w wireResponse) result(r Request) (Result, error) {
	out := Result{Model: w.Model, Answers: make(map[string]Answer, len(w.Answers))}
	for name, a := range w.Answers {
		q, ok := r.Questions[name]
		if !ok {
			return Result{}, fmt.Errorf("%w: an answer to %q, which was not asked", ErrMismatch, name)
		}
		ans := Answer{Probabilities: a.Probabilities}
		if a.Confidence != nil {
			ans.Confidence, ans.Rated = *a.Confidence, true
		}
		switch q.Kind {
		case Choice:
			if a.Choice == nil {
				return Result{}, fmt.Errorf("%w: %q has no choice", ErrMismatch, name)
			}
			ans.Choice = *a.Choice
		case Score:
			if a.Score == nil || math.IsNaN(*a.Score) || math.IsInf(*a.Score, 0) {
				return Result{}, fmt.Errorf("%w: %q has no score", ErrMismatch, name)
			}
			ans.Score = int(math.Round(*a.Score))
		case Bool:
			if a.Probability == nil {
				return Result{}, fmt.Errorf("%w: %q has no probability", ErrMismatch, name)
			}
			ans.Probability = *a.Probability
		}
		out.Answers[name] = ans
	}
	return out, nil
}

// noRedirect keeps a request, and the key in it, where it was sent.
func noRedirect(req *http.Request, via []*http.Request) error {
	return redirect.Policy{None: true}.Check(req, via)
}

// postJSON sends body as JSON to url and reads the JSON answer into out. A status other
// than 200 is an error that says the status only: the body may echo the state.
func postJSON(ctx context.Context, c *http.Client, url, bearer string, body, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := c.Do(req)
	if err != nil {
		var ue interface{ Unwrap() error }
		if errors.As(err, &ue) {
			err = ue.Unwrap() // the URL is the caller's; a transport error need not repeat it
		}
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBody))
		return &StatusError{Code: resp.StatusCode}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return err
	}
	if len(data) > maxBody {
		return fmt.Errorf("%w: the answer is over %d bytes", ErrMismatch, maxBody)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("%w: the answer is not the expected JSON", ErrMismatch)
	}
	return nil
}

// StatusError is a provider's HTTP refusal.
type StatusError struct{ Code int }

func (e *StatusError) Error() string { return fmt.Sprintf("the provider answered HTTP %d", e.Code) }

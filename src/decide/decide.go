// Package decide answers small typed questions about a piece of state with a model:
// which model a job gets, how urgent a finding is, whether a trigger fires (atlas/rfc/
// 0039-typed-decisions.md). A question is a choice among options, a score among ordered
// levels, or a bool. An answer carries its probabilities and a confidence, and abstains
// when the confidence is under the threshold.
//
// A decision never replaces a deterministic security check: egress, permissions and
// sandbox admission stay rules, because a model can be confidently wrong. This package
// checks every answer a provider gives against the questions before it is used, so a
// provider that answers with something else is an error, not a decision.
package decide

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Kind is the type of a question.
type Kind string

// The kinds of question.
const (
	Choice Kind = "choice"
	Score  Kind = "score"
	Bool   Kind = "bool"
)

// The limits of a request.
const (
	MaxState        = 64 << 10
	MaxInstructions = 4 << 10
	MaxQuestions    = 32
	MaxOptions      = 255
	MinLevels       = 2
	MaxLevels       = 10
)

var nameRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Question is one typed question. Options are the options of a choice, or the levels of
// a score, lowest first. A bool has none.
type Question struct {
	Kind         Kind
	Instructions string
	Options      []string
}

// Request is a state and the questions about it.
type Request struct {
	State     string
	Questions map[string]Question
}

// Validate reports every problem of the request, or nil.
func (r Request) Validate() error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	switch {
	case strings.TrimSpace(r.State) == "":
		bad("the state is empty")
	case len(r.State) > MaxState:
		bad("the state is %d bytes, over %d", len(r.State), MaxState)
	}
	switch n := len(r.Questions); {
	case n == 0:
		bad("there is no question")
	case n > MaxQuestions:
		bad("%d questions, over %d", n, MaxQuestions)
	}
	for _, name := range slices.Sorted(maps.Keys(r.Questions)) {
		q := r.Questions[name]
		if !nameRE.MatchString(name) {
			bad("question %q: the name must be 1 to 64 letters, digits, - or _", name)
		}
		if len(q.Instructions) > MaxInstructions {
			bad("question %q: instructions are %d bytes, over %d", name, len(q.Instructions), MaxInstructions)
		}
		n := len(q.Options)
		switch q.Kind {
		case Choice:
			if n < 1 || n > MaxOptions {
				bad("question %q: a choice needs 1 to %d options, has %d", name, MaxOptions, n)
			}
		case Score:
			if n < MinLevels || n > MaxLevels {
				bad("question %q: a score needs %d to %d levels, has %d", name, MinLevels, MaxLevels, n)
			}
		case Bool:
			if n != 0 {
				bad("question %q: a bool takes no options or levels", name)
			}
		default:
			bad("question %q: unknown type %q, want choice, score or bool", name, q.Kind)
			continue
		}
		seen := map[string]bool{}
		for _, o := range q.Options {
			switch {
			case o == "":
				bad("question %q: an option is empty", name)
			case seen[o] && q.Kind == Choice:
				bad("question %q: option %q is listed twice", name, o)
			}
			seen[o] = true
		}
	}
	return errors.Join(errs...)
}

// Answer is the answer to one question. Of Choice, Score and Value only the field of the
// question's kind is set, and none when Abstained.
type Answer struct {
	Choice        string
	Score         int // the position among the levels, from 0
	Value         bool
	Probability   float64 // a bool: the probability of yes
	Probabilities map[string]float64
	Confidence    float64
	Abstained     bool
	Rated         bool // whether Confidence is set: a provider that gave none leaves it false
}

// Result is what a provider returns: answers by question name, and the model.
type Result struct {
	Answers map[string]Answer
	Model   string
}

// Provider answers a request. It returns answers the caller checks with Settle.
type Provider interface {
	// Name is local, jev, agent or human.
	Name() string
	// Decide asks the provider. The request is valid. An error is the provider's: not
	// reachable, refused, or an answer it cannot read.
	Decide(ctx context.Context, r Request) (Result, error)
}

// ErrMismatch is wrapped by the error of an answer that does not match its question.
var ErrMismatch = errors.New("the provider's answer does not match the questions")

// Settle checks every answer of res against the questions of r, fills the confidence a
// provider left out from its probabilities, and abstains where the confidence is under
// threshold. It returns the answers to use. A missing answer, an option that was not
// asked, a score out of range or a probability outside 0 to 1 is ErrMismatch.
func Settle(r Request, res Result, threshold float64) (map[string]Answer, error) {
	out := make(map[string]Answer, len(r.Questions))
	for name, q := range r.Questions {
		a, ok := res.Answers[name]
		if !ok {
			return nil, fmt.Errorf("%w: no answer to %q", ErrMismatch, name)
		}
		a, err := settleOne(q, a)
		if err != nil {
			return nil, fmt.Errorf("%w: %q: %w", ErrMismatch, name, err)
		}
		if a.Abstained || a.Confidence < threshold {
			a.Abstained = true
			a.Choice, a.Score, a.Value = "", 0, false
		}
		out[name] = a
	}
	for name := range res.Answers {
		if _, ok := r.Questions[name]; !ok {
			return nil, fmt.Errorf("%w: an answer to %q, which was not asked", ErrMismatch, name)
		}
	}
	return out, nil
}

func settleOne(q Question, a Answer) (Answer, error) {
	if a.Abstained { // a provider that chose not to answer: nothing to check
		return Answer{Abstained: true, Rated: true}, nil
	}
	for k, p := range a.Probabilities {
		if !prob(p) {
			return a, fmt.Errorf("probability %v of %q is not between 0 and 1", p, k)
		}
	}
	if a.Rated && !prob(a.Confidence) {
		return a, fmt.Errorf("confidence %v is not between 0 and 1", a.Confidence)
	}
	switch q.Kind {
	case Choice:
		if !slices.Contains(q.Options, a.Choice) {
			return a, fmt.Errorf("choice %q is not one of the options", a.Choice)
		}
		for k := range a.Probabilities {
			if !slices.Contains(q.Options, k) {
				return a, fmt.Errorf("probability for %q, which is not an option", k)
			}
		}
		if !a.Rated {
			a.Confidence = a.Probabilities[a.Choice] // 0 when there are none: abstain
		}
	case Score:
		if a.Score < 0 || a.Score >= len(q.Options) {
			return a, fmt.Errorf("score %d is outside the %d levels", a.Score, len(q.Options))
		}
		for k := range a.Probabilities {
			if i, err := strconv.Atoi(k); err != nil || i < 0 || i >= len(q.Options) {
				return a, fmt.Errorf("probability for %q, which is not a level", k)
			}
		}
		if !a.Rated {
			a.Confidence = a.Probabilities[strconv.Itoa(a.Score)]
		}
	case Bool:
		if !prob(a.Probability) {
			return a, fmt.Errorf("probability %v is not between 0 and 1", a.Probability)
		}
		a.Value = a.Probability >= 0.5
		if !a.Rated {
			a.Confidence = math.Max(a.Probability, 1-a.Probability)
		}
	}
	a.Rated = true
	return a, nil
}

func prob(p float64) bool { return p >= 0 && p <= 1 && !math.IsNaN(p) }

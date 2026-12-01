package decide

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/inorbithr/ahto/src/runs"
)

// loggedAnswer is an answer as the decisions table keeps it: the settled pick and how
// sure it was, never the question or the state.
type loggedAnswer struct {
	Type          Kind               `json:"type"`
	Choice        string             `json:"choice,omitempty"`
	Score         *int               `json:"score,omitempty"`
	Value         *bool              `json:"value,omitempty"`
	Probability   *float64           `json:"probability,omitempty"`
	Probabilities map[string]float64 `json:"probabilities,omitempty"`
	Confidence    float64            `json:"confidence"`
	Abstained     bool               `json:"abstained"`
}

// decisionRow is the row of the decisions table for one call. It holds a hash of the
// state and of the question names, never the state or the questions.
func decisionRow(hash func(string) string, r Request, who, provider, model string, latency time.Duration, answers map[string]Answer) runs.Decision {
	out := make(map[string]loggedAnswer, len(answers))
	abstained := false
	for name, a := range answers {
		l := loggedAnswer{Type: r.Questions[name].Kind, Probabilities: a.Probabilities, Confidence: a.Confidence, Abstained: a.Abstained}
		if a.Abstained {
			abstained = true
		} else {
			switch r.Questions[name].Kind {
			case Choice:
				l.Choice = a.Choice
			case Score:
				l.Score = &a.Score
			case Bool:
				l.Value, l.Probability = &a.Value, &a.Probability
			}
		}
		out[name] = l
	}
	js, _ := json.Marshal(out) // plain values: it cannot fail
	return runs.Decision{
		Caller: who, Provider: provider, Model: model,
		QuestionsHash: runs.QuestionsHash(keys(r.Questions)),
		StateHash:     hash(r.State),
		Answers:       string(js), LatencyMS: latency.Milliseconds(), Abstained: abstained,
		Calibrated: Calibrated(provider),
	}
}

// outcomesJSON checks what really happened against the questions the decision asked (the
// types its logged answers carry) and gives it as the JSON the table keeps: a choice's
// option, a score's position counted from 0, true or false for a bool.
func outcomesJSON(answers string, outcomes map[string]string) (string, error) {
	var logged map[string]loggedAnswer
	if err := json.Unmarshal([]byte(answers), &logged); err != nil {
		return "", errors.New("the decision's answers cannot be read")
	}
	out := make(map[string]any, len(outcomes))
	for name, v := range outcomes {
		a, ok := logged[name]
		if !ok {
			return "", fmt.Errorf("the decision did not ask %q", name)
		}
		switch a.Type {
		case Bool:
			b, err := strconv.ParseBool(v)
			if err != nil {
				return "", fmt.Errorf("outcome %q: want true or false", name)
			}
			out[name] = b
		case Score:
			i, err := strconv.Atoi(v)
			if err != nil || i < 0 || i >= MaxLevels {
				return "", fmt.Errorf("outcome %q: want a position from 0 to %d", name, MaxLevels-1)
			}
			out[name] = i
		default:
			if v == "" || len(v) > 4096 {
				return "", fmt.Errorf("outcome %q: want the option that was right", name)
			}
			out[name] = v
		}
	}
	js, _ := json.Marshal(out)
	return string(js), nil
}

func keys(m map[string]Question) []string {
	return slices.Collect(maps.Keys(m))
}

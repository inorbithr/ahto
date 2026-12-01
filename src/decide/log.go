package decide

import (
	"encoding/json"
	"maps"
	"slices"
	"time"

	"github.com/inorbithr/ahto/src/runs"
)

// loggedAnswer is an answer as the decisions table keeps it: the settled pick and how
// sure it was, never the question or the state.
type loggedAnswer struct {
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
func decisionRow(r Request, who, provider, model string, latency time.Duration, answers map[string]Answer) runs.Decision {
	out := make(map[string]loggedAnswer, len(answers))
	abstained := false
	for name, a := range answers {
		l := loggedAnswer{Probabilities: a.Probabilities, Confidence: a.Confidence, Abstained: a.Abstained}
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
		StateHash:     runs.Hash(r.State),
		Answers:       string(js), LatencyMS: latency.Milliseconds(), Abstained: abstained,
	}
}

func keys(m map[string]Question) []string {
	return slices.Collect(maps.Keys(m))
}

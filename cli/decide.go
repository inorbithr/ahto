package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	ucli "github.com/urfave/cli/v3"

	decidev1 "github.com/inorbithr/ahto/sdk/go/ahto/decide/v1"
)

// maxStateRead bounds what `ahto decide` reads from standard input; the service answers
// a state over its own limit with INVALID_ARGUMENT, this only stops an unbounded pipe.
const maxStateRead = 1 << 20

// DecideCommand returns the "decide" command: put typed questions about a state to the
// decide service of the gateway (atlas/rfc/0039). A decision informs a choice; it never
// stands in for a rule that decides what is allowed.
func DecideCommand() *ucli.Command {
	return &ucli.Command{
		Name:      "decide",
		Usage:     "ask typed questions about a state and read the answers with their probabilities",
		ArgsUsage: "[state]",
		Description: "The state is the argument, or standard input when there is none or it is -. Name a question with " +
			"--choice name=a|b|c, --score name=low|mid|high (levels, lowest first) or --bool name, and give it " +
			"instructions with --instructions name=text. An answer below the confidence threshold (--threshold, else " +
			"decide.threshold) abstains, for every provider; the agent provider's confidence is not calibrated. To record what really " +
			"happened for a decision, give --outcome <decision id> and name=value arguments (an option, a score's " +
			"position, true or false) instead of a state.",
		Category: "Agents and peers",
		Flags: []ucli.Flag{
			gatewayFlag(""),
			&ucli.StringSliceFlag{Name: "choice", Usage: "a question to pick one option, name=a|b|c; repeat for more"},
			&ucli.StringSliceFlag{Name: "score", Usage: "a question to rate on levels, name=low|mid|high; repeat for more"},
			&ucli.StringSliceFlag{Name: "bool", Usage: "a yes or no question by name; repeat for more"},
			&ucli.StringSliceFlag{Name: "instructions", Usage: "what to weigh for a question, name=text; repeat for more"},
			&ucli.StringFlag{Name: "outcome", Usage: "a decision id: record what really happened with name=value arguments, instead of deciding"},
			&ucli.StringFlag{Name: "provider", Usage: "local, jev, agent or human, or an order such as agent,human (the person is asked only what the agent abstained on); default decide.provider"},
			&ucli.FloatFlag{Name: "threshold", Usage: "abstain below this confidence, 0 to 1; default decide.threshold (none for the agent provider)"},
			outputFlag(),
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			if cmd.IsSet("outcome") {
				return recordOutcome(ctx, cmd)
			}
			req, err := decideRequest(cmd)
			if err != nil {
				return err
			}
			return withGateway(ctx, cmd, decidev1.NewDecideServiceClient, func(ctx context.Context, dc decidev1.DecideServiceClient) error {
				out, err := dc.Decide(ctx, req)
				if err != nil {
					return err
				}
				t := newTable(len(out.GetAnswers()), "QUESTION", "ANSWER", "CONFIDENCE", "CALIBRATED", "PROVIDER", "MODEL", "DECISION")
				for _, name := range slices.Sorted(maps.Keys(out.GetAnswers())) {
					a := out.GetAnswers()[name]
					t.Add(name, answerText(req.GetQuestions()[name], a), fmt.Sprintf("%.2f", a.GetConfidence()), cmp.Or(yes(out.GetCalibrated()), "no"), out.GetProvider(), out.GetModel(), out.GetDecisionId())
				}
				return printProto(cmd, []*decidev1.DecideResponse{out}, out, t)
			})
		},
	}
}

// recordOutcome is `ahto decide --outcome <id> name=value...`: what really happened.
func recordOutcome(ctx context.Context, cmd *ucli.Command) error {
	req := &decidev1.RecordOutcomeRequest{DecisionId: cmd.String("outcome"), Outcomes: map[string]string{}}
	for _, a := range cmd.Args().Slice() {
		name, v, ok := strings.Cut(a, "=")
		if !ok || name == "" {
			return fmt.Errorf("outcome %q: want name=value", a)
		}
		req.Outcomes[name] = v
	}
	return withGateway(ctx, cmd, decidev1.NewDecideServiceClient, func(ctx context.Context, dc decidev1.DecideServiceClient) error {
		out, err := dc.RecordOutcome(ctx, req)
		if err != nil {
			return err
		}
		if textOutput(cmd) {
			_, err = fmt.Fprintln(cmd.Root().Writer, "recorded")
			return err
		}
		return printProto(cmd, []*decidev1.RecordOutcomeResponse{out}, out, table{})
	})
}

// decideRequest builds the request the flags and the state describe.
func decideRequest(cmd *ucli.Command) (*decidev1.DecideRequest, error) {
	state, err := decideState(cmd)
	if err != nil {
		return nil, err
	}
	req := &decidev1.DecideRequest{State: state, Questions: map[string]*decidev1.Question{}, Provider: cmd.String("provider")}
	if cmd.IsSet("threshold") {
		t := cmd.Float("threshold")
		req.Threshold = &t
	}
	var errs []error
	add := func(name string, q *decidev1.Question) {
		if _, dup := req.Questions[name]; dup {
			errs = append(errs, fmt.Errorf("question %q is given twice", name))
			return
		}
		req.Questions[name] = q
	}
	for _, v := range cmd.StringSlice("choice") {
		name, opts, ok := splitList(v)
		if !ok {
			errs = append(errs, fmt.Errorf("--choice %q: want name=a|b|c", v))
			continue
		}
		add(name, &decidev1.Question{Type: decidev1.QuestionType_QUESTION_TYPE_CHOICE, Options: opts})
	}
	for _, v := range cmd.StringSlice("score") {
		name, levels, ok := splitList(v)
		if !ok {
			errs = append(errs, fmt.Errorf("--score %q: want name=low|mid|high", v))
			continue
		}
		add(name, &decidev1.Question{Type: decidev1.QuestionType_QUESTION_TYPE_SCORE, Levels: levels})
	}
	for _, name := range cmd.StringSlice("bool") {
		add(name, &decidev1.Question{Type: decidev1.QuestionType_QUESTION_TYPE_BOOL})
	}
	for _, v := range cmd.StringSlice("instructions") {
		name, text, ok := strings.Cut(v, "=")
		q := req.Questions[name]
		if !ok || q == nil {
			errs = append(errs, fmt.Errorf("--instructions %q: want name=text for a question that is asked", v))
			continue
		}
		q.Instructions = text
	}
	return req, errors.Join(errs...)
}

// decideState is the state argument, or standard input for none or -.
func decideState(cmd *ucli.Command) (string, error) {
	if a := cmd.Args().First(); a != "" && a != "-" {
		return a, nil
	}
	b, err := io.ReadAll(io.LimitReader(cmd.Root().Reader, maxStateRead+1))
	if err != nil {
		return "", err
	}
	if len(b) > maxStateRead {
		return "", fmt.Errorf("the state on standard input is over %d bytes", maxStateRead)
	}
	return string(b), nil
}

// splitList cuts name=a|b|c into the name and its list.
func splitList(v string) (string, []string, bool) {
	name, list, ok := strings.Cut(v, "=")
	if !ok || name == "" || list == "" {
		return "", nil, false
	}
	return name, strings.Split(list, "|"), true
}

// answerText is one answer in a line: the pick, or abstained.
func answerText(q *decidev1.Question, a *decidev1.Answer) string {
	switch {
	case a.GetAbstained():
		return "abstained"
	case q.GetType() == decidev1.QuestionType_QUESTION_TYPE_CHOICE:
		return a.GetChoice()
	case q.GetType() == decidev1.QuestionType_QUESTION_TYPE_SCORE:
		if i := int(a.GetScore()); i >= 0 && i < len(q.GetLevels()) {
			return fmt.Sprintf("%s (%d)", q.GetLevels()[i], i)
		}
		return fmt.Sprint(a.GetScore())
	}
	if a.GetValue() {
		return fmt.Sprintf("yes (%.2f)", a.GetProbability())
	}
	return fmt.Sprintf("no (%.2f)", a.GetProbability())
}

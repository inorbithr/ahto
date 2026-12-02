package decide

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"time"

	"github.com/inorbithr/ahto/src/internal/childenv"
	"github.com/inorbithr/ahto/src/internal/procgroup"
)

// Reply is what a person answered to one question. Of Choice, Score and Value only the
// field of the question's kind is read. Abstain is a person who chose not to answer.
type Reply struct {
	Choice  string
	Score   int // the position among the levels, from 0
	Value   bool
	Abstain bool
}

// Approver puts the questions to a person and waits for their replies, by question name.
// A question with no reply is abstained. It returns when the person has answered, or with
// ctx's error when ctx ends first.
type Approver interface {
	Ask(ctx context.Context, r Request) (map[string]Reply, error)
}

// HumanProvider files the questions to a person through an Approver and returns their
// replies as the answers, so the same Settle checks them. A person is sure of what they
// say, so a reply has confidence 1; one who does not answer in time abstains.
type HumanProvider struct{ approver Approver }

// NewHuman is the human provider over approver.
func NewHuman(approver Approver) *HumanProvider { return &HumanProvider{approver: approver} }

// Name is Human.
func (*HumanProvider) Name() string { return Human }

// Decide asks the person. A deadline that passes before they answer abstains every
// question (decide.human.timeout); a cancelled ctx is an error.
func (p *HumanProvider) Decide(ctx context.Context, r Request) (Result, error) {
	replies, err := p.approver.Ask(ctx, r)
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		replies = nil // nobody answered in time
	case ctx.Err() != nil:
		return Result{}, ctx.Err()
	case err != nil:
		return Result{}, err
	}
	res := Result{Model: Human, Answers: make(map[string]Answer, len(r.Questions))}
	for name, q := range r.Questions {
		rep, ok := replies[name]
		if !ok || rep.Abstain {
			res.Answers[name] = Answer{Abstained: true, Rated: true}
			continue
		}
		a := Answer{Confidence: 1, Rated: true}
		switch q.Kind {
		case Choice:
			a.Choice, a.Probabilities = rep.Choice, map[string]float64{rep.Choice: 1}
		case Score:
			a.Score, a.Probabilities = rep.Score, map[string]float64{strconv.Itoa(rep.Score): 1}
		case Bool:
			a.Probability = 0
			if rep.Value {
				a.Probability = 1
			}
		}
		res.Answers[name] = a
	}
	return res, nil
}

// CommandApprover is the person-side that ships: it runs decide.human.command, writes
// the request to its stdin as JSON (the wire of wire.go) and reads the person's reply from
// its stdout:
//
//	{"answers": {name: {"choice": "..."} | {"score": 1} | {"value": true} | {"abstain": true}}}
//
// The command is whatever shows the question to a person and collects the answer: a
// script that sends a notification and waits, or one that opens a prompt. It runs with a short
// environment (childenv.Base) and is killed, with every process it started, when ctx ends.
type CommandApprover struct{ argv []string }

// NewCommandApprover is the approver for the command argv (a program and its arguments).
func NewCommandApprover(argv []string) *CommandApprover {
	return &CommandApprover{argv: append([]string(nil), argv...)}
}

type humanReply struct {
	Choice  *string `json:"choice"`
	Score   *int    `json:"score"`
	Value   *bool   `json:"value"`
	Abstain bool    `json:"abstain"`
}

// Ask runs the command.
func (c *CommandApprover) Ask(ctx context.Context, r Request) (map[string]Reply, error) {
	in, err := json.Marshal(newWireRequest(r))
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, c.argv[0], c.argv[1:]...) //nolint:gosec // the program is decide.human.command, set by whoever runs the gateway
	cmd.Stdin, cmd.Stdout = bytes.NewReader(in), &limitWriter{w: &out, n: maxBody}
	cmd.Env = childenv.Build(os.Environ(), childenv.Base) // not the gateway's keys
	cmd.WaitDelay = time.Second
	procgroup.Kill(cmd)
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("the human command failed: %w", err) // never its output: it may echo the state
	}
	var w struct {
		Answers map[string]humanReply `json:"answers"`
	}
	if err := json.Unmarshal(out.Bytes(), &w); err != nil {
		return nil, fmt.Errorf("%w: the human command did not answer with JSON", ErrMismatch)
	}
	reps := make(map[string]Reply, len(w.Answers))
	for name, a := range w.Answers {
		q, ok := r.Questions[name]
		if !ok {
			return nil, fmt.Errorf("%w: an answer to %q, which was not asked", ErrMismatch, name)
		}
		rep := Reply{Abstain: a.Abstain}
		if !a.Abstain {
			switch {
			case q.Kind == Choice && a.Choice != nil:
				rep.Choice = *a.Choice
			case q.Kind == Score && a.Score != nil:
				rep.Score = *a.Score
			case q.Kind == Bool && a.Value != nil:
				rep.Value = *a.Value
			default:
				return nil, fmt.Errorf("%w: %q has no %s answer", ErrMismatch, name, q.Kind)
			}
		}
		reps[name] = rep
	}
	return reps, nil
}

// limitWriter fails a write past n bytes, so a command cannot fill memory.
type limitWriter struct {
	w io.Writer
	n int
}

func (l *limitWriter) Write(p []byte) (int, error) {
	if len(p) > l.n {
		return 0, fmt.Errorf("%w: the answer is over %d bytes", ErrMismatch, maxBody)
	}
	l.n -= len(p)
	return l.w.Write(p)
}

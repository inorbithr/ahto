package task

// A lesson is an entry of a role's log that says what to do, when, and on what proof
// (atlas/rfc/0068). It is private to the role: its words are answered to the holder's lease
// token, or to a call that asks with include_private, which the gateway keeps for the admin
// grant (and with sign-in off, on a gateway open to other machines, for the write token). Every
// other answer says how many it left out. No refusal quotes a lesson's words.

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/types/known/timestamppb"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
)

const (
	entryLesson = "lesson"

	lessonTextMax  = 160
	lessonCheckMax = 120
	lessonValues   = 8   // of one condition
	lessonValueMax = 200 // characters
	lessonSalt     = 16  // random bytes

	lessonActive   = "active"
	lessonProposed = "proposed"
	lessonScope    = "role"
)

// roleWhen is a lesson's load rule, taskv1.RoleWhen in the body of its op.
type roleWhen struct {
	Start       bool     `json:"start,omitempty"`
	Files       []string `json:"files,omitempty"`
	Commands    []string `json:"commands,omitempty"`
	Tools       []string `json:"tools,omitempty"`
	RepeatError bool     `json:"repeat_error,omitempty"`
}

func (w *roleWhen) proto() *taskv1.RoleWhen {
	if w == nil {
		return nil
	}
	return &taskv1.RoleWhen{Start: w.Start, Files: w.Files, Commands: w.Commands, Tools: w.Tools, RepeatError: w.RepeatError}
}

// lists are the conditions that hold values, by name.
func (w *roleWhen) lists() map[string][]string {
	if w == nil {
		return nil
	}
	return map[string][]string{"files": w.Files, "commands": w.Commands, "tools": w.Tools}
}

// lessonFields reads the fields only a lesson has into ev: as written, for checkLesson to
// judge, then masked. hit says something was.
func lessonFields(ev *roleEvent, req *taskv1.NoteRoleRequest) (hit bool, err error) {
	ev.Standing, ev.Scope = req.GetStanding(), req.GetScope()
	ev.Said, ev.Check = strings.TrimSpace(req.GetSaid()), strings.TrimSpace(req.GetCheck())
	if w := req.GetWhen(); w != nil {
		ev.When = &roleWhen{Start: w.GetStart(), Files: slices.Clone(w.GetFiles()), Commands: slices.Clone(w.GetCommands()), Tools: slices.Clone(w.GetTools()), RepeatError: w.GetRepeatError()}
	}
	if at := req.GetExpiresAt(); at != nil {
		if err := at.CheckValid(); err != nil {
			return false, invalid("expires_at: %v", err)
		}
		t := at.AsTime()
		ev.ExpiresAt = &t
	}
	if ev.Kind == entryLesson {
		if ev.Scope == "" {
			ev.Scope = lessonScope
		}
		if ev.Standing == "" {
			ev.Standing = lessonProposed
			if ev.Said != "" {
				ev.Standing = lessonActive
			}
		}
		// The op's id is a hash over its body: with these a short lesson whose words are
		// gone cannot be guessed and confirmed.
		var b [lessonSalt]byte
		if _, err := rand.Read(b[:]); err != nil {
			return false, err
		}
		ev.Salt = hex.EncodeToString(b[:])
	}
	if err := checkLesson(ev); err != nil {
		return false, invalid("%v", err)
	}
	mask := func(s *string, limit int) {
		var m bool
		*s, m = clean(*s, limit)
		hit = hit || m
	}
	mask(&ev.Said, roleTextMax)
	mask(&ev.Check, lessonCheckMax)
	for _, l := range ev.When.lists() {
		for i := range l {
			mask(&l[i], lessonValueMax)
		}
	}
	return hit, nil
}

// checkLesson is what a lesson must be, asked of a note and of an imported event alike; an
// event of another kind may have none of its fields.
func checkLesson(ev *roleEvent) error {
	if ev.Kind != entryLesson {
		if ev.Standing != "" || ev.When != nil || ev.Said != "" || ev.Scope != "" || ev.ExpiresAt != nil || ev.Check != "" || ev.Salt != "" {
			return errors.New("standing, when, said, scope, expires_at and check are for the kind lesson only")
		}
		return nil
	}
	for _, f := range []struct {
		name, text string
		limit      int
	}{{"text", ev.Text, lessonTextMax}, {"said", ev.Said, roleTextMax}, {"check", ev.Check, lessonCheckMax}} {
		if n := utf8.RuneCountInString(f.text); n > f.limit {
			return fmt.Errorf("a lesson's %s is at most %d characters, this is %d", f.name, f.limit, n)
		}
	}
	proof, need := []string{"test", "commit", "pr"}, "what failed and then passed, as a test, commit or pr reference"
	if ev.Said != "" {
		proof, need = []string{"history", "ask"}, "the message the owner's sentence stands in, as a history or ask reference"
	}
	switch {
	case ev.Text == "":
		return errors.New("a lesson needs text: what to do")
	case ev.Standing != lessonActive && ev.Standing != lessonProposed:
		return fmt.Errorf("standing is not one of %s, %s", lessonActive, lessonProposed)
	case ev.Standing == lessonActive && ev.Said == "":
		return errors.New("a lesson is active only with the owner's own sentence in said; without it, it is proposed")
	case ev.Scope != lessonScope:
		return fmt.Errorf("scope is not %s: a lesson cannot be shared yet", lessonScope)
	case !slices.ContainsFunc(ev.Refs, func(r roleRef) bool { return slices.Contains(proof, r.Kind) && r.Ref != "" }):
		return errors.New("a lesson needs its proof in refs: " + need)
	case ev.ExpiresAt != nil && timestamppb.New(*ev.ExpiresAt).CheckValid() != nil:
		return errors.New("expires_at is not a time")
	}
	if b, err := hex.DecodeString(ev.Salt); err != nil || len(b) != lessonSalt {
		return errors.New("a lesson's event needs its random bytes")
	}
	return checkWhen(ev.When)
}

func checkWhen(w *roleWhen) error {
	set := w != nil && (w.Start || w.RepeatError)
	for name, l := range w.lists() {
		if len(l) > lessonValues {
			return fmt.Errorf("when.%s holds %d values: at most %d", name, len(l), lessonValues)
		}
		for _, v := range l {
			if strings.TrimSpace(v) == "" {
				return fmt.Errorf("when.%s holds an empty value", name)
			}
			if utf8.RuneCountInString(v) > lessonValueMax {
				return fmt.Errorf("a value of when.%s is longer than %d characters", name, lessonValueMax)
			}
		}
		set = set || len(l) > 0
	}
	if !set {
		return errors.New("a lesson needs when, with at least one of start, files, commands, tools and repeat_error")
	}
	return nil
}

// lessonKey is a key for a lesson that names none. It is random and not a count, so a log
// that came back without its lessons (an export that left them out) cannot give one twice.
func lessonKey() (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return entryLesson + "-" + hex.EncodeToString(b[:]), nil
}

// lesson says whether the op is a role's lesson. It reads the body the way the fold does, not
// its text: an imported body may spell the same JSON in another way.
func (o *op) lesson() bool {
	if o.Kind != "comment" || !strings.Contains(o.Task, "/") {
		return false
	}
	var b struct {
		Role *struct {
			Kind string `json:"kind"`
		} `json:"role"`
	}
	return json.Unmarshal([]byte(o.Body), &b) == nil && b.Role != nil && b.Role.Kind == entryLesson
}

// opsProto is ops as an answer has them: without the lessons, and how many those were, unless
// private.
func opsProto(ops []*op, private bool) (out []*taskv1.Op, withheld int32) {
	for _, o := range ops {
		if !private && o.lesson() {
			withheld++
			continue
		}
		out = append(out, o.proto())
	}
	return out, withheld
}

// roleRead is what a caller may read of a role.
type roleRead struct {
	full    bool   // the log; else the restricted view
	token   string // the lease token the call carries: the holder's opens the lessons
	private bool   // the lessons without the token (include_private)
}

// expires is the expiry as the answer has it.
func expires(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}

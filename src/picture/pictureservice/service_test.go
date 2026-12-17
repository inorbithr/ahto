package pictureservice

import (
	"context"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	picturev1 "github.com/inorbithr/ahto/sdk/go/ahto/picture/v1"
	"github.com/inorbithr/ahto/src/picture"
)

const seq = `{"kind":"sequence","participants":[{"id":"a","label":"A"},{"id":"b","label":"B"}],"steps":[{"from":"a","to":"b","text":"hi"}]}`

func TestMake(t *testing.T) {
	s, ctx := New(), context.Background()
	key := "sk-ant-" + "abcdefghij1234567890" // short and made up: the cautious mask takes it
	r, err := s.Make(ctx, &picturev1.MakeRequest{Source: strings.Replace(seq, `"hi"`, `"key `+key+`"`, 1), For: "option_two"})
	if err != nil || len(r.Refusals) != 0 || r.MadeBy != picturev1.MadeBy_MADE_BY_VIEW {
		t.Fatalf("%v %+v", err, r)
	}
	if strings.Contains(string(r.Picture), key) || strings.Contains(r.Text, key) || !strings.Contains(string(r.Picture), `"for":"option_two"`) || !strings.HasPrefix(r.Text, "1. A → B:") {
		t.Errorf("picture %s text %q", r.Picture, r.Text)
	}
	if c, err := s.Check(ctx, &picturev1.CheckRequest{Picture: r.Picture}); err != nil || !c.Ok {
		t.Errorf("made picture fails Check: %v %v", err, c)
	}
	m, err := s.Make(ctx, &picturev1.MakeRequest{Source: "graph TD\nA-->B"})
	if err != nil || m.MadeBy != picturev1.MadeBy_MADE_BY_MERMAID || len(m.Picture) == 0 {
		t.Errorf("mermaid: %v %+v", err, m)
	}
	m, err = s.Make(ctx, &picturev1.MakeRequest{Source: "pie title Pets"})
	if err != nil || m.MadeBy != picturev1.MadeBy_MADE_BY_TEXT || m.Reason == "" {
		t.Errorf("text: %v %+v", err, m)
	}
}

func TestMakeRefusesWhole(t *testing.T) {
	s, ctx := New(), context.Background()
	for name, req := range map[string]*picturev1.MakeRequest{
		"unknown key":  {Source: strings.Replace(seq, `"kind"`, `"script":"x","kind"`, 1)},
		"empty":        {Source: " "},
		"wrong for":    {Source: strings.Replace(seq, `"kind"`, `"for":"option_one","kind"`, 1), For: "option_two"},
		"a list":       {Source: "[1]"},
		"over the max": {Source: seq, MaxBytes: 50},
	} {
		r, err := s.Make(ctx, req)
		if err != nil || len(r.Refusals) != 1 || len(r.Picture) != 0 || r.Text != "" || r.Refusals[0].Code == "" {
			t.Errorf("%s: %v %+v", name, err, r)
		}
	}
	r, _ := s.Make(ctx, &picturev1.MakeRequest{Source: seq, MaxBytes: 50})
	if r.Refusals[0].Code != string(picture.CodeTooBig) {
		t.Errorf("max_bytes: %+v", r.Refusals)
	}
	r, _ = s.Make(ctx, &picturev1.MakeRequest{Source: strings.Replace(seq, `"kind"`, `"script":"x","kind"`, 1)})
	if r.Refusals[0].Code != string(picture.CodeUnknownKey) || r.Refusals[0].Path != "script" {
		t.Errorf("unknown key: %+v", r.Refusals)
	}
	for _, req := range []*picturev1.MakeRequest{{Source: seq, MaxBytes: -1}, {Source: seq, MaxBytes: picture.MaxBytes + 1}, {Source: strings.Repeat("a", picture.MaxBytes+1)}} {
		if _, err := s.Make(ctx, req); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%v: %v", len(req.Source), err)
		}
	}
}

func TestCheck(t *testing.T) {
	s, ctx := New(), context.Background()
	if r, err := s.Check(ctx, &picturev1.CheckRequest{Picture: []byte(seq)}); err != nil || !r.Ok || len(r.Refusals) != 0 {
		t.Errorf("good: %v %v", err, r)
	}
	// Check masks nothing: a secret is not a refusal and stays as it is.
	key := "sk-ant-" + "abcdefghij1234567890"
	if r, _ := s.Check(ctx, &picturev1.CheckRequest{Picture: []byte(strings.Replace(seq, `"hi"`, `"`+key+`"`, 1))}); !r.Ok {
		t.Errorf("a secret refused: %v", r)
	}
	r, err := s.Check(ctx, &picturev1.CheckRequest{Picture: []byte(strings.Replace(seq, `"to":"b"`, `"to":"z"`, 1))})
	if err != nil || r.Ok || len(r.Refusals) != 1 || r.Refusals[0].Code != string(picture.CodeDangling) {
		t.Errorf("dangling: %v %v", err, r)
	}
	if _, err := s.Check(ctx, &picturev1.CheckRequest{Picture: make([]byte, picture.MaxBytes+1)}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("over 1 MiB: %v", err)
	}
}

func TestLocal(t *testing.T) {
	l, err := New().Local()
	if err != nil || l.Name != Name || l.Desc == nil {
		t.Fatalf("%v %+v", err, l)
	}
}

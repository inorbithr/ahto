package bundle

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/lake"
)

func TestTipsOfAndDue(t *testing.T) {
	a := lake.Manifest{Repos: map[string]lake.RepoState{"r1": {CompleteTips: []string{"t1", "t2"}}}}
	b := lake.Manifest{Repos: map[string]lake.RepoState{"r1": {CompleteTips: []string{"t2", "t1"}}}}
	c := lake.Manifest{Repos: map[string]lake.RepoState{"r1": {CompleteTips: []string{"t1", "t3"}}}}
	gone := lake.Manifest{Repos: map[string]lake.RepoState{"r1": {CompleteTips: []string{"t1", "t2"}}, "r2": {CompleteTips: []string{"x"}, Removed: true}}}
	if TipsOf(a) != TipsOf(b) || TipsOf(a) != TipsOf(gone) {
		t.Error("order and removed repositories must not change the tips")
	}
	if TipsOf(a) == TipsOf(c) {
		t.Error("a moved tip must change the tips")
	}
	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	week := 7 * 24 * time.Hour
	st := State{Tips: TipsOf(a), PublishedAt: now.Add(-2 * week)}
	for _, tc := range []struct {
		name string
		s    State
		tips string
		want bool
	}{
		{"empty lake, no state", State{}, TipsOf(lake.Manifest{}), false},
		{"empty lake, with state", st, "", false},
		{"first publish", State{}, TipsOf(a), true},
		{"tip unchanged", st, TipsOf(a), false},
		{"moved and old enough", st, TipsOf(c), true},
		{"moved but too soon", State{Tips: TipsOf(a), PublishedAt: now.Add(-time.Hour)}, TipsOf(c), false},
	} {
		if got, why := tc.s.Due(tc.tips, now, week); got != tc.want || (!got && why == "") {
			t.Errorf("%s: due=%v why=%q", tc.name, got, why)
		}
	}
}

func TestStateFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "go.json")
	if s, err := LoadState(path); err != nil || s.Tips != "" {
		t.Fatalf("missing file is empty state: %v %v", s, err)
	}
	want := State{Tips: "x", PublishedAt: time.Unix(5, 0).UTC(), IDs: []string{"a", "b"}}
	if err := want.Save(path); err != nil {
		t.Fatal(err)
	}
	got, err := LoadState(path)
	if err != nil || got.Tips != "x" || len(got.IDs) != 2 || !got.PublishedAt.Equal(want.PublishedAt) {
		t.Fatalf("round trip: %+v %v", got, err)
	}
}

func TestPruneKeepsLastN(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	var ids []string
	for _, id := range []string{"r1", "r2", "r3", "r4"} {
		p := r.publisher()
		p.ID = id
		if _, err := p.Publish(ctx, r.m); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	left, err := r.publisher().Prune(ctx, ids, 2)
	if err != nil || len(left) != 2 || left[0] != "r3" {
		t.Fatalf("left %v err %v", left, err)
	}
	for _, id := range []string{"r1", "r2"} {
		if _, ok := r.obj("crawls/" + id + "/manifest.json"); ok {
			t.Errorf("%s manifest should be gone", id)
		}
		if _, ok := r.obj("crawls/" + id + "/manifest.sig"); ok {
			t.Errorf("%s signature should be gone", id)
		}
	}
	for _, id := range []string{"r3", "r4"} {
		if _, ok := r.obj("crawls/" + id + "/manifest.json"); !ok {
			t.Errorf("%s manifest must stay", id)
		}
	}
	if _, ok := r.obj("crawls/latest.json"); !ok {
		t.Error("latest.json must stay")
	}
	if left, _ := r.publisher().Prune(ctx, []string{"r3"}, 3); len(left) != 1 {
		t.Error("nothing to prune under keep")
	}
}

func TestStateAddDedupes(t *testing.T) {
	s := State{IDs: []string{"a", "b", "c"}}
	if got := fmt.Sprint(s.Add("b")); got != "[a c b]" {
		t.Errorf("Add(b) = %s, want [a c b]", got)
	}
	if got := fmt.Sprint(s.Add("d")); got != "[a b c d]" {
		t.Errorf("Add(d) = %s, want [a b c d]", got)
	}
	if len(s.IDs) != 3 {
		t.Errorf("Add changed the receiver: %v", s.IDs)
	}
}

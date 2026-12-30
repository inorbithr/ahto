package crawl

import (
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
)

// A crawl reports every stage in order, once each started, with the input and the read
// stage's count complete at its end.
func TestCrawlProgress(t *testing.T) {
	var mu sync.Mutex
	var got []Progress
	o := Options{
		Selection: Selection{AllBranches: true, Tags: []string{"*"}},
		Progress: func(p Progress) {
			mu.Lock()
			defer mu.Unlock()
			got = append(got, p)
		},
	}
	src := fixture(t)
	crawlOnce(t, testSettings(t), src, o)

	var stages []string
	last := map[string]Progress{}
	for _, p := range got {
		if p.Input == "" {
			t.Fatalf("report without input: %+v", p)
		}
		if len(stages) == 0 || stages[len(stages)-1] != p.Stage {
			stages = append(stages, p.Stage)
		}
		last[p.Stage] = p
	}
	head := git.OID(strings.TrimSpace(gittest.Git(t, src, "rev-parse", "HEAD")))
	if last[StageDiscover].Newest != "" || last[StageFetch].Newest != head || last[StagePublish].Newest != head {
		t.Errorf("newest %q, %q, %q; want none, then %s", last[StageDiscover].Newest, last[StageFetch].Newest, last[StagePublish].Newest, head)
	}
	want := []string{StageDiscover, StageFetch, StageKeep, StageList, StageRead, StageDiff, StageBlobs, StageWrite, StagePublish}
	if !slices.Equal(stages, want) {
		t.Fatalf("stages %v, want %v", stages, want)
	}
	if r := last[StageRead]; r.Total == 0 || r.Done != r.Total {
		t.Errorf("read ended at %+v", r)
	}
	if b := last[StageBlobs]; b.Total != 5 || b.Done != 5 {
		t.Errorf("blobs ended at %+v, want 5 of 5", b)
	}
	if d := last[StageDiscover].Detail; !strings.Contains(d, "selected") {
		t.Errorf("discover detail %q does not name the refs", d)
	}
}

func TestGitCounts(t *testing.T) {
	for line, want := range map[string][2]int64{
		"Receiving objects:  45% (450/1000), 1.20 MiB | 2.40 MiB/s": {450, 1000},
		"remote: Counting objects: 100% (9/9), done.":               {9, 9},
		"remote: Enumerating objects: 9, done.":                     {0, 0},
		"Resolving deltas: (x/y)":                                   {0, 0},
		"":                                                          {0, 0},
	} {
		if d, tot := gitCounts(line); d != want[0] || tot != want[1] {
			t.Errorf("gitCounts(%q) = %d, %d, want %v", line, d, tot, want)
		}
	}
}

func TestRefList(t *testing.T) {
	sel := Selected{Commits: nil}
	if got := refList(sel); got != "nothing selected" {
		t.Errorf("empty = %q", got)
	}
	for _, n := range []string{"a", "b", "c", "d", "e", "f"} {
		sel.Refs = append(sel.Refs, git.AdvertisedRef{Name: "refs/heads/" + n})
	}
	if got := refList(sel); !strings.HasPrefix(got, "6 selected: refs/heads/a,") || !strings.HasSuffix(got, "and 2 more") {
		t.Errorf("six = %q", got)
	}
}

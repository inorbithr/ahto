package p2p

import (
	"sync"
	"testing"
)

// Replace sets both lists in one step: every check sees the lists of one settings file.
func TestSharesReplace(t *testing.T) {
	const repo = "example.com/acme/private"
	wide := []Network{{ID: "acme", Share: []Share{{Repo: "example.com/acme/*", Access: "read"}}}}
	s := NewShares(nil)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					if s.Allows("acme", repo, AccessRead) {
						t.Error("a barred repository was allowed")
						return
					}
				}
			}
		})
	}
	for range 20_000 {
		if err := s.Replace(wide, []string{repo}); err != nil {
			t.Fatal(err)
		}
		if err := s.Replace(nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	wg.Wait()
	if err := s.Replace(wide, []string{repo}); err != nil {
		t.Fatal(err)
	}
	if err := s.Replace(wide, []string{"bad[glob"}); err == nil || s.Allows("acme", repo, AccessRead) || !s.Allows("acme", "example.com/acme/open", AccessRead) {
		t.Errorf("a refused list changed something: %v", err)
	}
}

package p2p

import "testing"

func TestSharesAllows(t *testing.T) {
	nets := []Network{
		{ID: "acme", Share: []Share{{Repo: "example.com/acme/*", Access: "read"}, {Repo: "example.com/acme/app", Access: "run"}}},
		{ID: "demo"},
	}
	s := NewShares(nets)
	cases := []struct {
		network, repo string
		a             Access
		want          bool
	}{
		{"acme", "example.com/acme/lib", AccessRead, true},
		{"acme", "example.com/acme/lib", AccessRun, false},
		{"acme", "example.com/acme/app", AccessRun, true},
		{"acme", "example.com/acme/app", AccessRead, true}, // run implies read
		{"acme", "example.com/acme/app/sub", AccessRead, false},
		{"acme", "example.com/other/app", AccessRead, false},
		{"acme", "", AccessRead, false},
		{"acme", "example.com/acme/lib", AccessNone, false},
		{"demo", "example.com/acme/lib", AccessRead, false}, // no shares
		{"nope", "example.com/acme/lib", AccessRead, false}, // unknown network
	}
	for _, c := range cases {
		if got := s.Allows(c.network, c.repo, c.a); got != c.want {
			t.Errorf("Allows(%q, %q, %d) = %v, want %v", c.network, c.repo, c.a, got, c.want)
		}
	}

	nets[0].Share = nets[0].Share[1:] // reload without the glob
	s.Set(nets)
	if s.Allows("acme", "example.com/acme/lib", AccessRead) {
		t.Error("a removed share still allows")
	}
	if !s.Allows("acme", "example.com/acme/app", AccessRun) {
		t.Error("a kept share stopped allowing")
	}
	if got := s.List("acme"); len(got) != 1 || got[0] != (Share{Repo: "example.com/acme/app", Access: "run"}) {
		t.Errorf("List(acme) = %v, want the kept run share", got)
	}
	if got := s.List("demo"); got != nil {
		t.Errorf("List(demo) = %v, want nil", got)
	}
	s.Set([]Network{{ID: "acme", Share: []Share{{Repo: "example.com/x", Access: "write"}}}})
	if got := s.List("acme"); got != nil {
		t.Errorf("List kept an entry Set drops: %v", got)
	}
	if (&Shares{}).Allows("acme", "example.com/acme/app", AccessRead) {
		t.Error("empty Shares allows")
	}
	if NewShares([]Network{{ID: "x", Share: []Share{{Repo: "", Access: "run"}, {Repo: "*", Access: "write"}}}}).Allows("x", "a/b", AccessRead) {
		t.Error("an invalid entry shares")
	}
}

func BenchmarkSharesAllows(b *testing.B) {
	s := NewShares([]Network{{ID: "acme", Share: []Share{
		{Repo: "example.com/acme/*", Access: "read"},
		{Repo: "example.com/team/*", Access: "run"},
	}}})
	b.ReportAllocs()
	for b.Loop() {
		if !s.Allows("acme", "example.com/team/app", AccessRun) {
			b.Fatal("refused")
		}
	}
}

func TestSharesNilAllowsNothing(t *testing.T) {
	var s *Shares
	if s.Allows("acme", "example.com/acme/app", AccessRead) {
		t.Fatal("a nil Shares allowed a repository")
	}
}

// A never_share entry beats every share glob, however wide (RFC 0062), and a share or dispatch
// entry that names a barred repository outright refuses the config.
func TestSharesNeverBarsWideGlob(t *testing.T) {
	s := NewShares([]Network{{ID: "acme", Share: []Share{{Repo: "*/*/*", Access: "run"}}}})
	const private = "example.com/acme/private"
	if !s.Allows("acme", private, AccessRead) {
		t.Fatal("setup: the wide glob shares nothing")
	}
	if err := s.SetNever([]string{"example.com/acme/private", "example.com/closed/*"}); err != nil {
		t.Fatal(err)
	}
	for repo, want := range map[string]bool{
		private:                      false,
		"example.com/closed/app":     false,
		"example.com/closed/x":       false,
		"example.com/acme/public":    true,
		"example.com/acme/private-2": true,
	} {
		if got := s.Allows("acme", repo, AccessRun); got != want {
			t.Errorf("Allows(%q) = %v, want %v", repo, got, want)
		}
		if got := s.Barred(repo); got == want {
			t.Errorf("Barred(%q) = %v", repo, got)
		}
	}
	if !s.Barring() {
		t.Error("Barring is false with a list")
	}
	// A bad entry fails closed: the list in force stays, nothing is dropped (RFC 0062).
	if err := s.SetNever([]string{"example.com/acme/private", "bad[glob"}); err == nil {
		t.Error("a list with a bad glob was taken")
	}
	if !s.Barred(private) || !s.Barred("example.com/closed/app") {
		t.Error("a refused list changed the list in force")
	}
	_ = s.SetNever(nil)
	if s.Barring() || !s.Allows("acme", private, AccessRead) {
		t.Error("an emptied list still bars")
	}
	var none *Shares
	if none.Barred(private) || none.Barring() {
		t.Error("a nil Shares bars")
	}
}

func TestCheckNeverShare(t *testing.T) {
	never := []string{"example.com/acme/private", "example.com/closed/*"}
	nets := func(repo string) []Network {
		return []Network{{ID: "acme", Share: []Share{{Repo: repo, Access: "read"}}}}
	}
	for _, c := range []struct {
		name     string
		never    []string
		nets     []Network
		dispatch []string
		bad      bool
	}{
		{"nothing barred", nil, nets("example.com/acme/private"), []string{"example.com/acme/private"}, false},
		{"wide share is filtered at check time", never, nets("*/*/*"), []string{"example.com/*/*"}, false},
		{"explicit share", never, nets("example.com/acme/private"), nil, true},
		{"explicit share under a never glob", never, nets("example.com/closed/app"), nil, true},
		{"explicit dispatch repo", never, nil, []string{"example.com/closed/app"}, true},
		{"unrelated explicit entry", never, nets("example.com/acme/public"), []string{"example.com/acme/public"}, false},
		{"bad never glob", []string{"bad[glob"}, nil, nil, true},
	} {
		if err := CheckNeverShare(c.never, c.nets, c.dispatch); (err != nil) != c.bad {
			t.Errorf("%s: %v, want refusal %v", c.name, err, c.bad)
		}
	}
}

// BenchmarkSharesAllowsNever is BenchmarkSharesAllows with a never_share list that does not
// match: the cost of the rule on the path a shared repository takes.
func BenchmarkSharesAllowsNever(b *testing.B) {
	s := NewShares([]Network{{ID: "acme", Share: []Share{
		{Repo: "example.com/acme/*", Access: "read"},
		{Repo: "example.com/team/*", Access: "run"},
	}}})
	_ = s.SetNever([]string{"example.com/closed/*", "example.com/private/app"})
	b.ReportAllocs()
	for b.Loop() {
		if !s.Allows("acme", "example.com/team/app", AccessRun) {
			b.Fatal("refused")
		}
	}
}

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

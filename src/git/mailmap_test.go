package git

import "testing"

// TestMailmap checks the four line shapes, matching without regard to case, a name and
// email line winning over an email line, and a later line overriding an earlier one.
func TestMailmap(t *testing.T) {
	m := ParseMailmap([]byte(`# comment
Proper One <one@example.org>
<two@example.org> <Old.Two@Example.org>
Proper Three <three@example.org> <c3@example.org>
Proper Four <four@example.org> Commit Four <c4@example.org>
Only Email Line <c4@example.org>
Later Wins <one@example.org> # overrides the name of the first line
no email here
`))
	if m.Len() != 5 {
		t.Fatalf("Len %d, want 5", m.Len())
	}
	for _, c := range []struct {
		name, email, wantName, wantEmail string
		ok                               bool
	}{
		{"one", "ONE@example.org", "Later Wins", "ONE@example.org", true},
		{"Two", "old.two@example.org", "Two", "two@example.org", true},
		{"x", "c3@example.org", "Proper Three", "three@example.org", true},
		{"commit four", "C4@example.org", "Proper Four", "four@example.org", true},
		{"someone else", "c4@example.org", "Only Email Line", "c4@example.org", true},
		{"nobody", "nobody@example.org", "nobody", "nobody@example.org", false},
	} {
		n, e, ok := m.Map(c.name, c.email)
		if n != c.wantName || e != c.wantEmail || ok != c.ok {
			t.Errorf("Map(%q, %q) = %q, %q, %v; want %q, %q, %v", c.name, c.email, n, e, ok, c.wantName, c.wantEmail, c.ok)
		}
	}
	var none *Mailmap
	if n, e, ok := none.Map("a", "b"); n != "a" || e != "b" || ok || none.Len() != 0 {
		t.Fatalf("nil map: %q %q %v", n, e, ok)
	}
}

func TestSignedOffBy(t *testing.T) {
	for msg, want := range map[string]string{
		"fix\n\nSigned-off-by: Ada Lovelace <ada@example.org>\nSigned-off-by: B <b@example.org>\n": "Ada Lovelace",
		"fix\n\n  Signed-off-by:   <only@example.org>\nSigned-off-by: Second\n":                    "Second",
		"fix\n\nReviewed-by: C <c@example.org>\n":                                                  "",
	} {
		if got := SignedOffBy(msg); got != want {
			t.Errorf("SignedOffBy(%q) = %q, want %q", msg, got, want)
		}
	}
}

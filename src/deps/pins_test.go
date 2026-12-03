package deps

import (
	"regexp"
	"testing"
)

func TestParsePinsWorkflow(t *testing.T) {
	wf := []byte(`jobs:
  check:
    uses: org/shared/.github/workflows/ci.yml@v2
    steps:
      - uses: actions/checkout@0123456789abcdef0123456789abcdef01234567 # v4.2.1
      - uses: "jdx/mise-action@v2"
      - uses: ./local/action
      - uses: docker://alpine:3.20
      - uses: github/codeql-action/init@abcdefabcdefabcdefabcdefabcdefabcdefabcd # pinned
      - uses: actions/checkout@0123456789abcdef0123456789abcdef01234567 # v4.2.1
`)
	got, err := ParsePins(".github/workflows/ci.yml", wf)
	if err != nil {
		t.Fatal(err)
	}
	want := []Dependency{
		{Ecosystem: Actions, Name: "org/shared", Version: "v2", Direct: true, Path: ".github/workflows/ci.yml"},
		{Ecosystem: Actions, Name: "actions/checkout", Version: "v4.2.1", Direct: true, Path: ".github/workflows/ci.yml"},
		{Ecosystem: Actions, Name: "jdx/mise-action", Version: "v2", Direct: true, Path: ".github/workflows/ci.yml"},
		{Ecosystem: Actions, Name: "github/codeql-action", Version: "abcdefabcdefabcdefabcdefabcdefabcdefabcd", Direct: true, Path: ".github/workflows/ci.yml"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: got %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestParsePinsMise(t *testing.T) {
	got, err := ParsePins("mise.toml", []byte(`[tools]
go = "1.27.4"
node = ["24", "22"]
"go:golang.org/x/vuln/cmd/govulncheck" = { version = "1.10.0" }
python = { os = ["linux"] }

[tasks.x]
run = "true"
`))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"go": "1.27.4", "node": "24", "go:golang.org/x/vuln/cmd/govulncheck": "1.10.0"}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for _, d := range got {
		if d.Ecosystem != Mise || want[d.Name] != d.Version || !d.Direct {
			t.Errorf("got %+v", d)
		}
	}
	if _, err := ParsePins("go.mod", nil); err == nil {
		t.Error("go.mod read as pins")
	}
}

func TestPinPattern(t *testing.T) {
	re := regexp.MustCompile(PinPattern)
	for p, want := range map[string]bool{
		".github/workflows/ci.yml": true, ".github/workflows/a/b.yml": false, "x/action.yaml": true,
		"action.yml": true, "mise.toml": true, "tools/.mise.toml": true, "ci.yml": false, "notmise.toml": false,
	} {
		if re.MatchString(p) != want {
			t.Errorf("%s: want %v", p, want)
		}
	}
	if Compare(Actions, "v4.2.1", "v4.10.0") >= 0 || Compare(Mise, "24", "25") >= 0 {
		t.Error("pins compare as semver")
	}
}

func TestRewriteUses(t *testing.T) {
	old := "0123456789abcdef0123456789abcdef01234567"
	wf := []byte(`steps:
  - uses: actions/checkout@` + old + ` # v4.2.1
  - uses: actions/checkout@v4.2.1
  - uses: actions/setup-go@v4.2.1
  - uses: actions/checkout/sub@` + old + ` # v4.2.1
  - uses: actions/checkout@v4.1.0
`)
	calls := 0
	sha := func() (string, error) { calls++; return "fedcba9876543210fedcba9876543210fedcba98", nil }
	got, n, err := RewriteUses(wf, "actions/checkout", "v4.2.1", "v4.3.0", sha)
	if err != nil || n != 3 || calls != 1 {
		t.Fatalf("%d lines, %d calls, %v", n, calls, err)
	}
	want := `steps:
  - uses: actions/checkout@fedcba9876543210fedcba9876543210fedcba98 # v4.3.0
  - uses: actions/checkout@v4.3.0
  - uses: actions/setup-go@v4.2.1
  - uses: actions/checkout/sub@fedcba9876543210fedcba9876543210fedcba98 # v4.3.0
  - uses: actions/checkout@v4.1.0
`
	if string(got) != want {
		t.Errorf("got\n%s", got)
	}
	bare := []byte("  - uses: actions/checkout@" + old + "\n")
	if _, _, err := RewriteUses(bare, "actions/checkout", old, "v5", sha); err == nil {
		t.Error("a commit pin without a version comment moved")
	}
	if _, _, err := RewriteUses(wf, "actions/checkout", "v4.2.1", "v4.3.0", func() (string, error) { return "v4.3.0", nil }); err == nil {
		t.Error("a tag taken as a commit")
	}
	if !IsCommit(old) || IsCommit("v4") || IsCommit(old[:39]) {
		t.Error("IsCommit")
	}
}

func TestSetMise(t *testing.T) {
	toml := []byte(`[settings]
go = "1.27.3"

[tools]
  go = "1.27.3" # pinned
"go:golang.org/x/vuln/cmd/govulncheck" = '1.10.0'
node = ["24", "22"]
`)
	for _, c := range []struct{ name, from, to, line string }{
		{"go", "1.27.3", "1.27.4", `  go = "1.27.4" # pinned`},
		{"go:golang.org/x/vuln/cmd/govulncheck", "1.10.0", "1.11.0", `"go:golang.org/x/vuln/cmd/govulncheck" = '1.11.0'`},
		{"node", "24", "25", `node = ["25", "22"]`},
	} {
		got, ok := SetMise(toml, c.name, c.from, c.to)
		if !ok || !regexp.MustCompile(`(?m)^`+regexp.QuoteMeta(c.line)+`$`).Match(got) {
			t.Errorf("%s: %v\n%s", c.name, ok, got)
		}
		if !regexp.MustCompile(`(?m)^go = "1.27.3"$`).Match(got) {
			t.Errorf("%s: [settings] changed\n%s", c.name, got)
		}
	}
	if _, ok := SetMise(toml, "go", "1.26.0", "1.27.4"); ok {
		t.Error("a version not there moved")
	}
}

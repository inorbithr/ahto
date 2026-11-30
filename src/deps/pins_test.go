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
		{Actions, "org/shared", "v2", true, ".github/workflows/ci.yml"},
		{Actions, "actions/checkout", "v4.2.1", true, ".github/workflows/ci.yml"},
		{Actions, "jdx/mise-action", "v2", true, ".github/workflows/ci.yml"},
		{Actions, "github/codeql-action", "abcdefabcdefabcdefabcdefabcdefabcdefabcd", true, ".github/workflows/ci.yml"},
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

package cli

import (
	"bytes"
	"encoding/json"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/buildinfo"
	"github.com/inorbithr/ahto/src/lake"
)

// versionJSON is `ahto version -o json` as the raw array elements.
func versionJSON(t *testing.T) []json.RawMessage {
	t.Helper()
	var out, errOut bytes.Buffer
	cmd := New("test")
	cmd.Writer, cmd.ErrWriter = &out, &errOut
	if err := cmd.Run(t.Context(), []string{"ahto", "version", "-o", "json"}); err != nil {
		t.Fatal(err)
	}
	var els []json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &els); err != nil {
		t.Fatalf("not an array: %v\n%s", err, out.String())
	}
	// -o json is indented: compare the elements in their compact form.
	for i, el := range els {
		var b bytes.Buffer
		if err := json.Compact(&b, el); err != nil {
			t.Fatal(err)
		}
		els[i] = b.Bytes()
	}
	return els
}

// RFC 0054 section 3: the seven entries `ahto version -o json` had stay first, in the same
// order and shape; the new ones come after them, in the same shape. An old reader that looks
// an entry up by name, or reads a prefix, sees no difference.
func TestVersionJSONOldEntriesFirstNewAppended(t *testing.T) {
	els := versionJSON(t)
	old := []string{"ahto", "go", "git", "duckdb", "lake schema", "platform", "cgo"}
	added := []string{"channel", "installed-by", "build", "signer", "api-level", "capabilities"}
	if len(els) != len(old)+len(added) {
		t.Fatalf("%d entries, want %d: %s", len(els), len(old)+len(added), els)
	}
	for i, name := range append(append([]string(nil), old...), added...) {
		if !bytes.HasPrefix(els[i], []byte(`{"name":`+strconv.Quote(name)+`,"version":"`)) || !bytes.HasSuffix(els[i], []byte(`"}`)) {
			t.Errorf("entry %d is %s, want name %q first then version", i, els[i], name)
		}
	}
	// The entries that do not depend on the machine are byte for byte what they were.
	fixed := map[int]string{
		0: `{"name":"ahto","version":"test"}`,
		1: `{"name":"go","version":"` + runtime.Version() + `"}`,
		4: `{"name":"lake schema","version":"` + strconv.Itoa(lake.SchemaVersion) + `"}`,
		5: `{"name":"platform","version":"` + runtime.GOOS + "/" + runtime.GOARCH + `"}`,
	}
	for i, want := range fixed {
		if string(els[i]) != want {
			t.Errorf("entry %d = %s, want %s", i, els[i], want)
		}
	}
}

// A build from source (no ldflags: a test binary is one) says so in every new entry.
func TestVersionJSONSourceBuildDefaults(t *testing.T) {
	got := map[string]string{}
	for _, el := range versionJSON(t) {
		var c component
		if err := json.Unmarshal(el, &c); err != nil {
			t.Fatal(err)
		}
		got[c.Name] = c.Version
	}
	if got["channel"] != "source" || got["signer"] != "none" || got["api-level"] != strconv.Itoa(buildinfo.APILevel) {
		t.Errorf("source defaults: %v", got)
	}
	if !strings.HasSuffix(got["build"], " local") {
		t.Errorf("build = %q, want a local build", got["build"])
	}
	// A CI runner is a container, and the container wins over source.
	if got["installed-by"] != "source" && got["installed-by"] != "container" {
		t.Errorf("installed-by = %q, want source (or container) for version test", got["installed-by"])
	}
	if got["capabilities"] != strings.Join(buildinfo.Capabilities(), ",") || got["capabilities"] == "" {
		t.Errorf("capabilities = %q", got["capabilities"])
	}
}

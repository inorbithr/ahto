package deps

import (
	"testing"

	"github.com/inorbithr/ahto/src/filerole"
)

// A vendored path is vendored in deps the way filerole says it is.
func TestSkipFollowsFilerole(t *testing.T) {
	for _, p := range []string{"third_party/x/package.json", "a/vendor/b/go.mod", "web/node_modules/x/package.json",
		"web/bower_components/x/package.json", "ios/Pods/x/Podfile.lock", "go.mod", "web/package.json", "svc/Cargo.toml", "dist/package.json", "docs/package.json"} {
		if got, want := Skip(p), filerole.Of(p, "", false) == filerole.Vendor; got != want {
			t.Errorf("Skip(%q) = %v, filerole vendor = %v", p, got, want)
		}
	}
	if !Skip("third_party/x/go.mod") || Skip("go.mod") {
		t.Error("third_party")
	}
	if !Skip("pkg/testdata/go.mod") || !Skip("lib/.venv/x/requirements.txt") {
		t.Error("fixtures and installs stay skipped")
	}
}

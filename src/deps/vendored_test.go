package deps

import "testing"

func TestSkipVendored(t *testing.T) {
	for p, want := range map[string]bool{
		"vendor/x/go.mod": true, "web/node_modules/x/package.json": true, "third_party/x/go.mod": true,
		"ios/Pods/x/Podfile.lock": true, "web/bower_components/x/package.json": true,
		"pkg/testdata/go.mod": true, "lib/.venv/x/requirements.txt": true,
		"go.mod": false, "web/package.json": false, "dist/package.json": false,
		"external/foo/go.mod": false, "deps/go.mod": false, "debian/control": false,
	} {
		if got := Skip(p); got != want {
			t.Errorf("Skip(%q) = %v, want %v", p, got, want)
		}
	}
}

package filerole

import (
	"testing"

	"github.com/go-enry/go-enry/v2"
)

func TestOf(t *testing.T) {
	for _, c := range []struct {
		path, want string
		generated  bool
	}{
		{path: "devops/Dockerfile", want: Build},
		{path: "Dockerfile.dev", want: Build},
		{path: "docker-compose.yml", want: Build},
		{path: "Makefile", want: Build},
		{path: "scripts/release.mk", want: Build},
		{path: "mise.toml", want: Build},
		{path: ".github/workflows/ci.yml", want: CI},
		{path: ".gitlab-ci.yml", want: CI},
		{path: "Jenkinsfile", want: CI},
		{path: "pkg/chain/sync_test.go", want: Test},
		{path: "testdata/genesis.json", want: Test},
		{path: "ui/app/test/workbench-data.test.ts", want: Test},
		{path: "tests/test_api.py", want: Test},
		{path: "deploy/k8s/service.yaml", want: Deploy},
		{path: "devops/prometheus.yml", want: Deploy},
		{path: "infra/main.tf", want: Deploy},
		{path: "README.md", want: Docs},
		{path: "LICENSE", want: Docs},
		{path: "docs/design.md", want: Docs},
		{path: "atlas/rfc/0001-lake.md", want: Docs},
		{path: "go.mod", want: Config},
		{path: "go.sum", want: Config},
		{path: "package.json", want: Config},
		{path: "config/settings.yaml", want: Config},
		{path: ".gitignore", want: Config},
		{path: ".golangci.yml", want: Config},
		{path: "requirements.txt", want: Config},
		{path: "ui/public/logo.svg", want: Asset},
		{path: "assets/font.woff2", want: Asset},
		{path: "data/blocks.csv", want: Data},
		{path: "cmd/peerd/main.go", want: Code},
		{path: "pkg/chain/sync.go", want: Code},
		{path: "ui/app/src/views/city.tsx", want: Code},
		{path: "migrations/0001_init.sql", want: Code},
		{path: "scripts/build.sh", want: Code},
		{path: "sdk/go/ahto/source/v1/source.pb.go", generated: true, want: Generated},
		{path: "vendor/github.com/x/y/z.go", want: Vendor},
		{path: "node_modules/react/index.js", want: Vendor},
		{path: "notes.unknownext", want: Other},
	} {
		lang := enry.GetLanguage(c.path, nil)
		if got := Of(c.path, lang, c.generated); got != c.want {
			t.Errorf("Of(%q, %q) = %s, want %s", c.path, lang, got, c.want)
		}
	}
}

func TestVendorDir(t *testing.T) {
	for p, want := range map[string]bool{"vendor/a/b.go": true, "x/node_modules/y.js": true, "third_party/a.go": true,
		"ios/Pods/a.m": true, "dist/a.js": false, "cache/a.go": false, "deps/go.mod": false, "debian/control": false} {
		if got := VendorDir(p); got != want {
			t.Errorf("VendorDir(%q) = %v, want %v", p, got, want)
		}
	}
}

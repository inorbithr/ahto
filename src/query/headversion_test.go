package query

import "testing"

// The version files: the kernel's Makefile header as the demo's head has it, and the others.
func TestVersionFiles(t *testing.T) {
	mk := "# SPDX-License-Identifier: GPL-2.0\nVERSION = 7\nPATCHLEVEL = 4\nSUBLEVEL = 0\nEXTRAVERSION = -rc6\nNAME = Baby Opossum Posse\n\n# *DOCUMENTATION*\n"
	for _, c := range []struct{ file, body, want string }{
		{"Makefile", mk, "7.4.0-rc6"},
		{"Makefile", "VERSION = 6\nPATCHLEVEL = 6\nSUBLEVEL = 12\nEXTRAVERSION =\n", "6.6.12"},
		{"Makefile", "all:\n\tgo build\n", ""},
		{"VERSION", "v1.8.2\n", "1.8.2"},
		{"VERSION", "latest\n", ""},
		{"package.json", `{"name":"x","version":"2.1.0-rc1"}`, "2.1.0-rc1"},
		{"Cargo.toml", "[package]\nname = \"x\"\nversion = \"0.9.3\"\n", "0.9.3"},
		{"Cargo.toml", "[workspace]\nmembers = [\"a\"]\n[workspace.dependencies]\nversion = \"9.9.9\"\n", ""},
		{"Cargo.toml", "[dependencies]\nversion = \"9.9.9\"\n[package]\nname = \"x\"\nversion = \"0.9.3\"\n[dev-dependencies]\nversion = \"8.8.8\"\n", "0.9.3"},
	} {
		for _, vf := range versionFiles {
			if vf.file == c.file {
				if got, _ := vf.read([]byte(c.body)); got != c.want {
					t.Errorf("%s %q = %q, want %q", c.file, c.body, got, c.want)
				}
			}
		}
	}
}

func TestPreReleaseAndPerPackageTag(t *testing.T) {
	for v, want := range map[string]bool{"7.4.0-rc6": true, "2.1.0-RC1": true, "2.1.0-rc": true, "2.1.0-dev.3": true, "1.0.0-beta+x": true,
		"1.2.3-1": false, "1.2.3-r1": false, "2.1.0-devel": false, "2.1.0-predicate": false, "1.2.3": false} {
		if got := preRelease(v); got != want {
			t.Errorf("preRelease(%q) = %v, want %v", v, got, want)
		}
	}
	for tag, want := range map[string]bool{"pkg@1.2.0": true, "api-v1.2.0": true, "pkg/v1.2.0": true, "v1.2.0": false, "nightly": false} {
		if got := perPackageTag(tag); got != want {
			t.Errorf("perPackageTag(%q) = %v, want %v", tag, got, want)
		}
	}
}

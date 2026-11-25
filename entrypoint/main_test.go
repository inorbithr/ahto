package main

import (
	"slices"
	"testing"

	"github.com/0x19/ahto/src/config"
)

// The front's environments are the engine's (config.Environments).
func TestEnvironmentsMatchConfig(t *testing.T) {
	var want []string
	for _, e := range config.Environments() {
		want = append(want, string(e))
	}
	if !slices.Equal(environments, want) {
		t.Errorf("environments = %v, config.Environments = %v", environments, want)
	}
}

// parse takes only the plainest `files` command and leaves every other form to the engine.
func TestParse(t *testing.T) {
	defer func(v string) { version = v }(version)
	version = "v1"
	lake := []string{"AHTO_LAKE_DIR=/lake", "HOME=/home"}
	for _, c := range []struct {
		name string
		args []string
		env  []string
		want request
		ok   bool
	}{
		{"plain", []string{"files"}, lake, request{lake: "/lake", output: "text"}, true},
		{"every flag", []string{"--lake", "/l", "--env", "test", "files", "--repo", "r", "--at", "HEAD", "-o", "json", "src"}, nil,
			request{lake: "/l", repo: "r", at: "HEAD", output: "json", prefix: "src"}, true},
		{"flags with =", []string{"--lake=/l", "--env=staging", "files", "--repo=r", "--at=v1", "-o=csv"}, nil,
			request{lake: "/l", repo: "r", at: "v1", output: "csv"}, true},
		{"short env", []string{"-e", "production", "files"}, lake, request{lake: "/lake", output: "text"}, true},
		{"AHTO_ENV", []string{"files"}, append([]string{"AHTO_ENV=test"}, lake...), request{lake: "/lake", output: "text"}, true},

		{"dev build", nil, lake, request{}, false},
		{"another command", []string{"history", "a.go"}, lake, request{}, false},
		{"no command", []string{"--lake", "/l"}, nil, request{}, false},
		{"repeated flag", []string{"files", "--at", "a", "--at", "b"}, lake, request{}, false},
		{"repeated global", []string{"--lake", "/a", "--lake", "/b", "files"}, nil, request{}, false},
		{"flag after the prefix", []string{"files", "src", "--at", "a"}, lake, request{}, false},
		{"two prefixes", []string{"files", "a", "b"}, lake, request{}, false},
		{"unknown flag", []string{"files", "--verbose"}, lake, request{}, false},
		{"unknown format", []string{"files", "-o", "yaml"}, lake, request{}, false},
		{"flag as a value", []string{"files", "--at", "-o"}, lake, request{}, false},
		{"missing value", []string{"files", "--at"}, lake, request{}, false},
		{"--config", []string{"--config", "c.yaml", "files"}, lake, request{}, false},
		{"unknown env", []string{"--env", "dev", "files"}, lake, request{}, false},
		{"unknown AHTO_ENV", []string{"files"}, append([]string{"AHTO_ENV=prod"}, lake...), request{}, false},
		{"another AHTO_ variable", []string{"files"}, append([]string{"AHTO_LOG_LEVEL=debug"}, lake...), request{}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			args := c.args
			if c.name == "dev build" {
				version = "dev"
				defer func() { version = "v1" }()
				args = []string{"files"}
			}
			got, ok := parse(args, c.env)
			if ok != c.ok || (ok && got != c.want) {
				t.Errorf("parse(%q) = %+v, %v; want %+v, %v", args, got, ok, c.want, c.ok)
			}
		})
	}
}

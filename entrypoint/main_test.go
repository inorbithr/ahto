//go:build !ahto_light

package main

import (
	"bytes"
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/inorbithr/ahto/src/config"
)

// The cache path's environments are cli's (config.Environments).
func TestEnvironmentsMatchConfig(t *testing.T) {
	var want []string
	for _, e := range config.Environments() {
		want = append(want, string(e))
	}
	if !slices.Equal(environments, want) {
		t.Errorf("environments = %v, config.Environments = %v", environments, want)
	}
}

// parse takes only the plainest `files` command and leaves every other form to cli.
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

// The front skips its cache when the settings name lake locations, since it reads one lake.
func TestNamesLocations(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct {
		text string
		want bool
	}{
		{"lake:\n  dir: /x\n  locations:\n    - dir: /y\n      orgs: [h/o]\n", true},
		{"lake:\n  dir: /x\n", false},
		{"# locations: off\nlake:\n  dir: /x\n", false},
	} {
		file := filepath.Join(dir, "settings.yaml")
		if err := os.WriteFile(file, []byte(c.text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := namesLocations(file); got != c.want {
			t.Errorf("namesLocations(%q) = %v, want %v", c.text, got, c.want)
		}
	}
	if namesLocations("") || namesLocations(filepath.Join(dir, "none.yaml")) {
		t.Error("namesLocations is true with no file")
	}
}

// A panic in the command ends the process with code 2 and no crash: runWith recovers it.
func TestRunWithPanicExitsTwo(t *testing.T) {
	code := runWith([]string{"ahto", "serve"}, func(context.Context) error { panic("kaput") })
	if code != 2 {
		t.Errorf("code = %d", code)
	}
}

// A SIGTERM to the process, the way a container stop sends it, ends serve with exit 0 and
// leaves the line that names the signal; a panic leaves its line with the value (issue 1334).
func TestRunWithLogsTheCause(t *testing.T) {
	var buf bytes.Buffer
	old := log.Logger
	log.Logger = zerolog.New(&buf)
	t.Cleanup(func() { log.Logger = old })

	code := runWith([]string{"ahto", "serve"}, func(ctx context.Context) error {
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			return err
		}
		<-ctx.Done()
		return nil
	})
	if out := buf.String(); code != 0 || !strings.Contains(out, "stopping on a signal") || !strings.Contains(out, "ended after a signal") || !strings.Contains(out, "terminated") {
		t.Errorf("SIGTERM: code %d, log %q", code, out)
	}

	buf.Reset()
	code = runWith([]string{"ahto", "serve"}, func(context.Context) error { panic("kaput") })
	if out := buf.String(); code != 2 || !strings.Contains(out, "ended by a panic") || !strings.Contains(out, "kaput") {
		t.Errorf("panic: code %d, log %q", code, out)
	}
}

// After a panic in runWith the signal watch is stopped: a SIGTERM sent next is not taken by a
// leftover watch (its channel is unregistered), and a second run sees only its own signal.
func TestRunWithStopsTheSignalWatchAfterAPanic(t *testing.T) {
	_ = runWith([]string{"ahto", "serve"}, func(context.Context) error { panic("kaput") })
	got := make(chan os.Signal, 1)
	signal.Notify(got, syscall.SIGTERM)
	defer signal.Stop(got)
	var buf bytes.Buffer
	old := log.Logger
	log.Logger = zerolog.New(&buf)
	t.Cleanup(func() { log.Logger = old })
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	<-got
	time.Sleep(50 * time.Millisecond)
	if strings.Contains(buf.String(), "stopping on a signal") {
		t.Errorf("a watch from the panicked run still took the signal: %q", buf.String())
	}
}

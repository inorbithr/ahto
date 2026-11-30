package git

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/git/gittest"
)

func TestEnvDropsGit(t *testing.T) {
	t.Setenv("GIT_DIR", "/elsewhere")
	t.Setenv("GIT_CONFIG_PARAMETERS", "'core.hooksPath'='/evil'")
	t.Setenv("GIT_ASKPASS", "/bin/echo")
	t.Setenv("GIT_SSH", "/bin/evil")
	t.Setenv("AHTO_SECRET_TOKEN", "hunter2")
	t.Setenv("HTTPS_PROXY", "http://proxy.example:3128")
	r, err := NewRunner(Settings{Binary: gittest.FakeGit(t, "env"), SSHCommand: "ssh -F /dev/null"}, Target{Scheme: "https"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := r.Run(t.Context(), "", nil, "version")
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	for line := range strings.Lines(string(out)) {
		k, v, _ := strings.Cut(strings.TrimSpace(line), "=")
		env[k] = v
	}
	for _, k := range []string{"GIT_DIR", "GIT_ASKPASS", "GIT_SSH", "AHTO_SECRET_TOKEN"} {
		if v, ok := env[k]; ok {
			t.Errorf("%s=%s reached git", k, v)
		}
	}
	// git sets GIT_CONFIG_PARAMETERS itself from -c; the parent's value must not leak.
	if v := env["GIT_CONFIG_PARAMETERS"]; strings.Contains(v, "evil") {
		t.Errorf("the parent GIT_CONFIG_PARAMETERS reached git: %s", v)
	}
	for k, want := range map[string]string{
		"LC_ALL": "C", "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": "/dev/null",
		"GIT_TERMINAL_PROMPT": "0", "GIT_PROTOCOL_FROM_USER": "0", "GIT_NO_LAZY_FETCH": "1",
		"GIT_ALLOW_PROTOCOL": "https:ssh:git", "GIT_SSH_COMMAND": "ssh -F /dev/null",
		"HTTPS_PROXY": "http://proxy.example:3128",
	} {
		if env[k] != want {
			t.Errorf("%s = %q; want %q", k, env[k], want)
		}
	}
}

func TestRunEnvAddsForOneCall(t *testing.T) {
	r, err := NewRunner(Settings{Binary: gittest.FakeGit(t, "env")}, Target{})
	if err != nil {
		t.Fatal(err)
	}
	out, err := r.RunEnv(t.Context(), "", nil, []string{"GIT_INDEX_FILE=/scratch/index"}, "version")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "GIT_INDEX_FILE=/scratch/index\n") {
		t.Errorf("RunEnv did not pass GIT_INDEX_FILE:\n%s", out)
	}
	if out, err = r.Run(t.Context(), "", nil, "version"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "GIT_INDEX_FILE") {
		t.Errorf("GIT_INDEX_FILE leaked into a later Run:\n%s", out)
	}
}

func TestConfigArgs(t *testing.T) {
	var s Settings
	s.SetDefaults()
	pairs := func(args []string) []string {
		var p []string
		for i := 0; i+1 < len(args); i += 2 {
			if args[i] != "-c" {
				t.Fatalf("argument %d is %q, not -c", i, args[i])
			}
			p = append(p, args[i+1])
		}
		return p
	}
	https := pairs(configArgs(s, Target{Scheme: "https"}))
	for _, want := range []string{
		"core.hooksPath=/dev/null", "protocol.allow=never", "protocol.ext.allow=never",
		"transfer.fsckObjects=true", "fetch.fsckObjects=true", "core.fsmonitor=false",
		"safe.bareRepository=explicit", "gc.auto=0", "maintenance.auto=false",
		"fetch.recurseSubmodules=false", "submodule.recurse=false", "credential.helper=",
	} {
		if !slices.Contains(https, want) {
			t.Errorf("https config lacks %s", want)
		}
	}
	if slices.Contains(https, "http.followRedirects=false") {
		t.Error("redirects are off by default")
	}
	s.NoRedirects = true
	if !slices.Contains(pairs(configArgs(s, Target{Scheme: "https"})), "http.followRedirects=false") {
		t.Error("NoRedirects does not turn redirects off")
	}
	s.NoRedirects = false
	if slices.Contains(https, "protocol.file.allow=always") || slices.Contains(https, "protocol.http.allow=always") {
		t.Errorf("https config allows file or http: %v", https)
	}
	if !slices.Contains(pairs(configArgs(s, Target{Scheme: "file"})), "protocol.file.allow=always") {
		t.Error("file config does not allow file")
	}
	s.AllowHTTP, s.Fsck = true, false
	h := pairs(configArgs(s, Target{Scheme: "http"}))
	if !slices.Contains(h, "protocol.http.allow=always") || !slices.Contains(h, "transfer.fsckObjects=false") {
		t.Errorf("http config with fsck off: %v", h)
	}
	if got := allowedProtocols(s, Target{Scheme: "file"}); !slices.Equal(got, []string{"https", "ssh", "git", "file", "http"}) {
		t.Errorf("allowedProtocols = %v", got)
	}
}

func TestNewRunnerTargets(t *testing.T) {
	var s Settings
	s.SetDefaults()
	for scheme, ok := range map[string]bool{"": true, "https": true, "ssh": true, "git": true, "file": true, "http": false, "ext": false} {
		if _, err := NewRunner(s, Target{Scheme: scheme}); (err == nil) != ok {
			t.Errorf("NewRunner(%q) error = %v", scheme, err)
		}
	}
	s.AllowLocal = false
	if _, err := NewRunner(s, Target{Scheme: "file"}); err == nil {
		t.Error("a file target is allowed with allow_local off")
	}
}

func TestRunError(t *testing.T) {
	bin := gittest.FakeGit(t, `echo "fatal: could not read https://user:secret@example.com/r.git?token=abc" >&2; exit 128`)
	r, err := NewRunner(Settings{Binary: bin}, Target{Scheme: "https"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.Run(t.Context(), "", nil, "ls-remote", "https://user:secret@example.com/r.git")
	if ExitCode(err) != 128 {
		t.Fatalf("exit code = %d (%v)", ExitCode(err), err)
	}
	msg := err.Error()
	if strings.Contains(msg, "secret") || strings.Contains(msg, "token") || strings.Contains(msg, "-c") {
		t.Errorf("error holds a secret or the -c settings: %s", msg)
	}
	if !strings.Contains(msg, "https://***@example.com/r.git") {
		t.Errorf("error = %s", msg)
	}
}

func TestRunTimeoutKillsGroup(t *testing.T) {
	// The script starts a child that outlives a plain kill of git; the group kill
	// must end it, or Run would wait for its stdout to close.
	bin := gittest.FakeGit(t, "sleep 30 & sleep 30")
	r, err := NewRunner(Settings{Binary: bin, Timeout: 200 * time.Millisecond}, Target{})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = r.Run(t.Context(), "", nil, "fetch")
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err = %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("Run took %s after a 200ms timeout", d)
	}
}

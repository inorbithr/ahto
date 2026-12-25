package agent

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The claude image keeps the agent user away from the gateway: the ahto binary carries file
// capabilities, so it must not be executable by the agent user, and /data must not be
// listable by it. A runtime proof needs root and a container, so this reads the Dockerfile
// (deploy/docker/Dockerfile) and checks the lines that decide it.
func TestClaudeImageBinaryIsNotRunnableByTheAgent(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "deploy", "docker", "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	df := string(b)
	var lines []string
	for _, l := range strings.Split(strings.ReplaceAll(df, "\\\n", " "), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			lines = append(lines, l)
		}
	}
	code := strings.Join(lines, "\n")

	// The agent user is in its own group, never the gateway's group (ahto).
	if m := regexp.MustCompile(`adduser [^\n]*-G (\S+)[^\n]* agent\b`).FindStringSubmatch(code); m == nil || m[1] != "agent" {
		t.Errorf("the agent user must be in group agent only: %v", m)
	}
	// Every stage that sets the capabilities makes the binary root:<gateway group> 0750 first
	// (a chown drops them), and each final COPY of it says so too.
	caps := regexp.MustCompile(`(?m)^RUN (.*)setcap cap_setuid`).FindAllStringSubmatch(code, -1)
	if len(caps) != 2 {
		t.Fatalf("want two setcap stages, got %d", len(caps))
	}
	for _, c := range caps {
		if !strings.Contains(c[1], "chown root:ahto /usr/local/bin/ahto") || !strings.Contains(c[1], "chmod 0750 /usr/local/bin/ahto") {
			t.Errorf("setcap without root:ahto 0750 before it: %q", c[1])
		}
	}
	copies := regexp.MustCompile(`(?m)^COPY --from=claude-cap-\S+ (.*)$`).FindAllStringSubmatch(code, -1)
	if len(copies) != 2 {
		t.Fatalf("want two COPY --from=claude-cap-*, got %d", len(copies))
	}
	for _, c := range copies {
		if !strings.Contains(c[1], "--chown=root:ahto") || !strings.Contains(c[1], "--chmod=0750") {
			t.Errorf("the final copy of the binary lost root:ahto 0750: %q", c[1])
		}
	}
	// The data folder cannot be listed by others (the agent only passes through it to its home).
	if !strings.Contains(code, "-g ahto -m 0711 /data") {
		t.Error("/data is not made 0711")
	}
}

// `go mod download` reads the go.mod of every local replace, so the image copies each of those
// folders first. A missing one stops the image build only, which pull requests do not run.
func TestImageCopiesLocalModules(t *testing.T) {
	root := filepath.Join("..", "..")
	df, err := os.ReadFile(filepath.Join(root, "deploy", "docker", "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	mod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	before, _, ok := strings.Cut(string(df), "\nRUN go mod download")
	if !ok {
		t.Fatal("the Dockerfile has no RUN go mod download")
	}
	local := regexp.MustCompile(`(?m)=> \./(\S+)`).FindAllStringSubmatch(string(mod), -1)
	if len(local) == 0 {
		t.Fatal("found no local replace in go.mod")
	}
	for _, m := range local {
		if !strings.Contains(before+"\n", "\nCOPY "+m[1]+" "+m[1]+"\n") {
			t.Errorf("go.mod replaces a module with ./%s, and the Dockerfile does not copy it before go mod download", m[1])
		}
	}
}

// The files the gateway writes for a run are private to its user.
func TestRunMCPConfigIsPrivate(t *testing.T) {
	args := []string{"--mcp-config", `{"mcpServers":{}}`}
	servers := map[string]MCPServer{"x": {Headers: map[string]string{"Authorization": "x"}}}
	moved, done, err := privateMCPConfig(args, servers, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	fi, err := os.Stat(moved[1])
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mcp config is %v, want 0600", fi.Mode().Perm())
	}
}

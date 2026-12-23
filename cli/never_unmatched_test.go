package cli

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/git/gittest"
)

// The gateway logs a never_share entry that matches no repository of its lake, and no other.
func TestNeverShareUnmatchedIsLogged(t *testing.T) {
	gittest.RequireGit(t)
	p2pEnv(t)
	dir := t.TempDir()
	repo := filepath.Join(dir, "probe")
	gittest.Git(t, "", "init", "-q", "-b", "main", repo)
	gittest.Commit(t, repo, "a.go", "package a\n", "a")
	cfgPath := filepath.Join(dir, "ahto.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf(`never_share: ['file:%s/.git', 'file:/nowhere/misspelled']
p2p:
  enabled: true
  dir: %s
  nat: {port_map: false, autonat: false, hole_punching: false}
  networks:
    - {id: acme, listen: [/ip4/127.0.0.1/tcp/0]}
`, filepath.ToSlash(repo), filepath.Join(dir, "p2p")))
	lakeDir := filepath.Join(dir, "lake")
	add := New("test")
	add.Writer, add.ErrWriter = &bytes.Buffer{}, &bytes.Buffer{}
	if err := add.Run(t.Context(), []string{"ahto", "--config", cfgPath, "--log-level", "error", "--lake", lakeDir, "crawl", repo}); err != nil {
		t.Fatal(err)
	}
	key := New("test")
	key.Writer, key.ErrWriter = &bytes.Buffer{}, &bytes.Buffer{}
	if err := key.Run(t.Context(), []string{"ahto", "--config", cfgPath, "--log-level", "error", "p2p", "init"}); err != nil {
		t.Fatal(err)
	}
	var logged bytes.Buffer
	o := Options{EnvPrefix: EnvPrefix}
	cmd := &ucli.Command{
		Name: "ahto", Flags: append(Flags(o), &ucli.StringFlag{Name: "listen"}), Before: Before[Settings](o),
		Writer: &bytes.Buffer{}, ErrWriter: &bytes.Buffer{},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			_, net, stop, err := serveP2P(ctx)
			if err != nil {
				return err
			}
			defer stop()
			old := log.Logger
			log.Logger = zerolog.New(zerolog.SyncWriter(&logged))
			defer func() { log.Logger = old }()
			_, _, closeAll, err := gateway(ctx, cmd, nil, net)
			if err != nil {
				return err
			}
			closeAll()
			return nil
		},
	}
	if err := cmd.Run(t.Context(), []string{"ahto", "--config", cfgPath, "--log-level", "warn", "--lake", lakeDir}); err != nil {
		t.Fatal(err)
	}
	var lines []string
	for line := range strings.Lines(logged.String()) {
		if strings.Contains(line, "matches no repository") {
			lines = append(lines, line)
		}
	}
	if len(lines) != 1 || !strings.Contains(lines[0], `"entry":"file:/nowhere/misspelled"`) {
		t.Errorf("lines = %q", lines)
	}
}

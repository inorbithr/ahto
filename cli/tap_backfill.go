package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	"github.com/inorbithr/ahto/src/agenttap"
)

// backfillSessions is how many of the newest sessions of each agent --backfill reads.
const backfillSessions = 20

// backfillPost is the most of a post the CLI sends; the tap takes agenttap.MaxHook.
const backfillPost = agenttap.MaxHook / 2

// sessionFile is one session file of an agent: its id, where it is, and when it last changed.
type sessionFile struct {
	agent, id, path string
	mod             time.Time
}

// backfillResult is what a --backfill did, and all it prints: counts, never content.
type backfillResult struct {
	Sessions int `json:"sessions"` // read and sent
	Known    int `json:"already_in_tap"`
	Packets  int `json:"packets"`
	Skipped  int `json:"skipped_lines"`
}

// tapBackfill is `ahto agent tap --backfill`: it reads the newest session files of
// Claude Code and Codex on this machine, makes tap packets of them (agenttap.Backfill)
// and posts them to the gateway's tap over loopback. A session the tap already holds,
// from the wire or from an earlier backfill, is left alone. It runs once, on request.
func tapBackfill(ctx context.Context, cmd *ucli.Command, c debugv1.DebugServiceClient) error {
	agentName, id, n := cmd.String("agent"), cmd.String("session"), cmd.Int("sessions")
	cwd, _ := os.Getwd()
	var files []sessionFile
	if agentName == "" || agentName == "claude" {
		files = append(files, claudeSessions(claudeDir(), cwd, id, n)...)
	}
	if agentName == "" || agentName == "codex" {
		files = append(files, codexSessions(codexDir(), id, n)...)
	}
	info, err := c.ListAgentTraffic(ctx, &debugv1.ListAgentTrafficRequest{PageSize: 1})
	if err != nil {
		return err
	}
	if !info.GetEnabled() || info.GetAddr() == "" {
		return errors.New("the agent tap is off on this gateway; start `ahto serve` with --tap-listen")
	}
	var res backfillResult
	post := &backfillPoster{url: agenttap.TranscriptURL(info.GetAddr())}
	for _, f := range files {
		// The tap is asked for the session by its id: any packet there, from the wire or
		// from a backfill before, means the session is covered.
		have, err := c.ListAgentTraffic(ctx, &debugv1.ListAgentTrafficRequest{Filter: &debugv1.AgentTrafficFilter{Session: f.id}, PageSize: 1})
		if err != nil {
			return err
		}
		if len(have.GetPackets()) > 0 {
			res.Known++
			continue
		}
		st, err := backfillFile(ctx, f, post)
		if err != nil {
			return fmt.Errorf("%s session %s: %w", f.agent, f.id, err)
		}
		res.Sessions++
		res.Packets += st.Packets
		res.Skipped += st.Skipped
	}
	if err := post.flush(ctx); err != nil {
		return err
	}
	if o := cmd.String("output"); o != "text" {
		raw, _ := json.Marshal(res)
		_, err := fmt.Fprintf(cmd.Writer, "%s\n", raw)
		return err
	}
	_, err = fmt.Fprintf(cmd.Writer, "backfill: %d sessions read, %d already in the tap, %d packets sent, %d lines skipped\n",
		res.Sessions, res.Known, res.Packets, res.Skipped)
	return err
}

// backfillFile reads one session file into post.
func backfillFile(ctx context.Context, f sessionFile, post *backfillPoster) (agenttap.BackfillStats, error) {
	r, err := os.Open(f.path) //nolint:gosec // the person's own agent's session file
	if err != nil {
		return agenttap.BackfillStats{}, err
	}
	defer func() { _ = r.Close() }()
	var perr error
	b := agenttap.NewBackfill(f.agent == "claude", f.id, func(p *agenttap.Packet) {
		if perr == nil {
			perr = post.add(ctx, p)
		}
	})
	if err := b.Read(r); err != nil {
		return b.Stats(), err
	}
	return b.Stats(), perr
}

// backfillPoster batches packets as lines and posts them, a post at a time.
type backfillPoster struct {
	url string
	buf []byte
}

func (b *backfillPoster) add(ctx context.Context, p *agenttap.Packet) error {
	b.buf = p.AppendWire(b.buf)
	if len(b.buf) < backfillPost-64<<10 {
		return nil
	}
	return b.flush(ctx)
}

func (b *backfillPoster) flush(ctx context.Context) error {
	if len(b.buf) == 0 {
		return nil
	}
	body := b.buf
	b.buf = b.buf[:0]
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req) //nolint:gosec // the tap's own loopback address
	if err != nil {
		return fmt.Errorf("the agent tap did not take the packets: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<10))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the agent tap refused the packets: %s", resp.Status)
	}
	return nil
}

// claudeDir is where Claude Code keeps its state: CLAUDE_CONFIG_DIR, else ~/.claude
// (code.claude.com/docs/en/sessions, checked 2026-12-06).
func claudeDir() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude")
}

// codexDir is CODEX_HOME, else ~/.codex.
func codexDir() string {
	if d := os.Getenv("CODEX_HOME"); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".codex")
}

// claudeProject is the name Claude Code gives the project of a working directory: every
// character that is not a letter or a digit becomes '-'.
func claudeProject(cwd string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, cwd)
}

// claudeSessions are the newest n transcripts of the project of cwd under dir, or the one
// named id in any project. Subagent transcripts, in the session's own folder, are not read.
func claudeSessions(dir, cwd, id string, n int) []sessionFile {
	if dir == "" {
		return nil
	}
	projects := filepath.Join(dir, "projects")
	var dirs []string
	if id != "" {
		dirs, _ = filepath.Glob(filepath.Join(projects, "*"))
	} else if name := claudeProject(cwd); cwd != "" {
		dirs = []string{filepath.Join(projects, name)}
		if len(name) > 200 { // a long name is cut and given a suffix of Claude Code's own
			dirs, _ = filepath.Glob(filepath.Join(projects, name[:200]+"*"))
		}
	}
	var out []sessionFile
	for _, d := range dirs {
		es, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range es {
			stem, ok := strings.CutSuffix(e.Name(), ".jsonl")
			if !ok || e.IsDir() || (id != "" && stem != id) {
				continue
			}
			if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() {
				out = append(out, sessionFile{"claude", stem, filepath.Join(d, e.Name()), fi.ModTime()})
			}
		}
	}
	return newest(out, n)
}

// codexSessions are the newest n rollouts under dir/sessions, or the one whose file name
// ends in id. A rollout is named rollout-<time>-<id>.jsonl.
func codexSessions(dir, id string, n int) []sessionFile {
	if dir == "" {
		return nil
	}
	var out []sessionFile
	_ = filepath.WalkDir(filepath.Join(dir, "sessions"), func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return nil //nolint:nilerr // a folder that cannot be read has no sessions to give
		}
		stem, ok := strings.CutSuffix(e.Name(), ".jsonl")
		if !ok || !strings.HasPrefix(stem, "rollout-") || len(stem) < len("rollout-")+19+1+36 {
			return nil
		}
		sid := stem[len(stem)-36:]
		if id != "" && sid != id {
			return nil
		}
		if fi, err := e.Info(); err == nil {
			out = append(out, sessionFile{"codex", sid, path, fi.ModTime()})
		}
		return nil
	})
	return newest(out, n)
}

// newest is the n most recently changed of files, newest first.
func newest(files []sessionFile, n int) []sessionFile {
	slices.SortFunc(files, func(a, b sessionFile) int { return b.mod.Compare(a.mod) })
	if n > 0 && len(files) > n {
		files = files[:n]
	}
	return files
}

package cli

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	ucli "github.com/urfave/cli/v3"
)

// rawWatch sends a GET with HTTP/1.1 over a plain connection, as a terminal does: no
// client library, so no Accept-Encoding of its own. extra is more header lines.
func rawWatch(t *testing.T, addr, path string, extra ...string) (*rawReply, *bufio.Reader) {
	t.Helper()
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	req := "GET " + path + " HTTP/1.1\r\nHost: " + addr + "\r\nConnection: close\r\n" + strings.Join(extra, "") + "\r\n"
	if _, err := io.WriteString(conn, req); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	res, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Body.Close() })
	return &rawReply{res.StatusCode, res.Header, res.TransferEncoding}, bufio.NewReader(res.Body)
}

// rawReply is the head of the answer to rawWatch.
type rawReply struct {
	StatusCode       int
	Header           http.Header
	TransferEncoding []string
}

// eventIDs reads a server-sent event stream to its end: the id of each message, and the text.
func eventIDs(t *testing.T, r *bufio.Reader) (ids []string, text string) {
	t.Helper()
	var b strings.Builder
	for {
		line, err := r.ReadString('\n')
		b.WriteString(line)
		if id, ok := strings.CutPrefix(line, "id: "); ok {
			ids = append(ids, strings.TrimSpace(id))
		}
		if err != nil {
			return ids, b.String()
		}
	}
}

// WatchRun over REST on plain HTTP/1.1 (RFC 0030, addition 2): a client that sends no
// Accept-Encoding reads each event as it is flushed, not at the end; the answer has no
// Content-Encoding and is chunked; a request that offers gzip and zstd gets the same,
// uncompressed. Every message has an id: line, and Last-Event-ID resumes after it.
func TestWatchRunSSEPlainHTTP1(t *testing.T) {
	release := make(chan struct{})
	chat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hel\"}}]}\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"lo.\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":1}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(chat.Close)
	var once sync.Once
	closeRelease := func() { once.Do(func() { close(release) }) }
	t.Cleanup(closeRelease)

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ahto.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf(`tasks:
  path: %s
runs:
  path: %s
debug:
  path: %s
agents:
  enabled: true
  default: ollama
  ollama:
    enabled: true
    base_url: %s/v1
    model: m1
`, filepath.Join(dir, "tasks.duckdb"), filepath.Join(dir, "runs", "runs.duckdb"), filepath.Join(dir, "debug.duckdb"), chat.URL))

	o := Options{EnvPrefix: EnvPrefix}
	cmd := &ucli.Command{
		Name: "serve", Flags: append(Flags(o), &ucli.StringFlag{Name: "listen"}), Before: Before[Settings](o),
		Writer: &bytes.Buffer{}, ErrWriter: &bytes.Buffer{},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			g, _, closeAll, err := gateway(ctx, cmd, nil, nil)
			if err != nil {
				return err
			}
			defer closeAll()
			srv := httptest.NewServer(g.Router())
			defer srv.Close()
			addr := srv.Listener.Addr().String()

			// Start a run that outlives this call, and read its first message: the run's id.
			req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/agents/ollama/runs", strings.NewReader(`{"prompt":"Say hello.","keep_running":true}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Ahto-Write", testWriteToken)
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				return err
			}
			br := bufio.NewReader(res.Body)
			_, _ = br.ReadString('\n') // event: message
			data, _ := br.ReadString('\n')
			_ = res.Body.Close() // the caller leaves
			var msg struct {
				RunID string `json:"run_id"`
			}
			decodeJSON(t, []byte(strings.TrimPrefix(strings.TrimSpace(data), "data: ")), &msg)
			if msg.RunID == "" {
				t.Fatalf("no run id in %q", data)
			}
			path := "/v1/agents/runs/" + msg.RunID + "/watch"

			// The run waits for the model: the watcher gets the rows already written, each as
			// it is flushed, and the stream stays open.
			wres, wr := rawWatch(t, addr, path)
			if wres.StatusCode != http.StatusOK || wres.Header.Get("Content-Type") != "text/event-stream" {
				t.Fatalf("watch: %d %s", wres.StatusCode, wres.Header.Get("Content-Type"))
			}
			if ce := wres.Header.Get("Content-Encoding"); ce != "" {
				t.Errorf("Content-Encoding %q on an event stream", ce)
			}
			if len(wres.TransferEncoding) != 1 || wres.TransferEncoding[0] != "chunked" {
				t.Errorf("transfer encoding %v, want chunked", wres.TransferEncoding)
			}
			seenPrompt := false
			for !seenPrompt {
				line, err := wr.ReadString('\n')
				if err != nil {
					t.Fatalf("the stream ended before the prompt row, while the run was still going: %v", err)
				}
				seenPrompt = strings.Contains(line, `"kind":"prompt"`)
			}
			// Only now does the model go on, so that row was read before the run ended.
			closeRelease()
			ids, text := eventIDs(t, wr)
			if !strings.Contains(text, "event: end") || len(ids) == 0 {
				t.Errorf("the rest of the stream: ids %v\n%s", ids, text)
			}

			// A request that offers compression gets the same stream, uncompressed; its ids
			// run 1 to the last row.
			cres, cr := rawWatch(t, addr, path, "Accept-Encoding: gzip, zstd\r\n")
			if ce := cres.Header.Get("Content-Encoding"); ce != "" {
				t.Errorf("Content-Encoding %q when compression was offered", ce)
			}
			all, ctext := eventIDs(t, cr)
			if len(all) < 4 || all[0] != "1" || !strings.Contains(ctext, "event: message\ndata: {") {
				t.Errorf("the stream with compression offered: ids %v\n%s", all, ctext)
			}

			// Last-Event-ID resumes after that id when the query says nothing; the query wins.
			_, lr := rawWatch(t, addr, path, "Last-Event-ID: 3\r\n")
			rest, _ := eventIDs(t, lr)
			if len(rest) != len(all)-3 || rest[0] != "4" {
				t.Errorf("after Last-Event-ID 3: %v of %v", rest, all)
			}
			_, qr := rawWatch(t, addr, path+"?after_seq=5", "Last-Event-ID: 3\r\n")
			if byQuery, _ := eventIDs(t, qr); len(byQuery) != len(all)-5 {
				t.Errorf("the query after_seq did not win: %v", byQuery)
			}
			return nil
		},
	}
	if err := cmd.Run(t.Context(), []string{"ahto", "--config", cfgPath, "--log-level", "error", "--lake", filepath.Join(dir, "lake")}); err != nil {
		t.Fatal(err)
	}
}

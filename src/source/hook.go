package source

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/syncer"
)

// hookPath is the GitHub webhook route: a push, a new branch or tag, or a release on a
// repository of the lake queues its sync at once instead of at its next scheduled one.
const hookPath = "/hooks/v1/github"

// hookEvents are the GitHub events that sync; any other event (ping among them) is
// answered and dropped.
var hookEvents = []string{"push", "create", "release"}

// readHookSecret reads lake.webhook.secret_file; nil when it is not set. A file that is
// set and cannot be read, or is empty, fails the server's start: a route that refuses
// every delivery is worse than none.
func readHookSecret(path string) ([]byte, error) {
	if path == "" {
		return nil, nil
	}
	b, err := os.ReadFile(path) //nolint:gosec // G304: the path is the operator's config
	if err != nil {
		return nil, fmt.Errorf("lake.webhook.secret_file: %w", err)
	}
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return nil, fmt.Errorf("lake.webhook.secret_file: %s is empty", path)
	}
	return b, nil
}

func (s *Server) hookSurface() protocol.Surface {
	return protocol.NewPublicSurface("github_hook", hookPath, func(*protocol.Gateway) http.Handler { return http.HandlerFunc(s.hook) })
}

// hookAnswer is what a delivery gets back; GitHub shows it on the webhook's page.
type hookAnswer struct {
	Status     string `json:"status"` // queued or ignored
	Reason     string `json:"reason,omitempty"`
	Job        string `json:"job,omitempty"`
	Repository string `json:"repository,omitempty"`
}

func (s *Server) hook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		protocol.Problem{Status: http.StatusMethodNotAllowed, Code: "method_not_allowed", Message: "the route does not take " + r.Method}.Write(w)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, protocol.MaxBodyBytes))
	if err != nil {
		protocol.Problem{Status: http.StatusRequestEntityTooLarge, Code: "too_large", Message: fmt.Sprintf("the body is larger than %d bytes", protocol.MaxBodyBytes)}.Write(w)
		return
	}
	if !signed(s.hookSecret, body, r.Header.Get("X-Hub-Signature-256")) {
		protocol.Problem{Status: http.StatusUnauthorized, Code: "bad_signature", Message: "X-Hub-Signature-256 is missing or does not match the webhook secret"}.Write(w)
		return
	}
	event := r.Header.Get("X-GitHub-Event")
	if !slices.Contains(hookEvents, event) {
		answerHook(w, hookAnswer{Status: "ignored", Reason: "event " + event + " does not sync"})
		return
	}
	var p struct {
		Repository struct {
			FullName string `json:"full_name"`
			CloneURL string `json:"clone_url"`
			HTMLURL  string `json:"html_url"`
			SSHURL   string `json:"ssh_url"`
		} `json:"repository"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		protocol.Problem{Status: http.StatusBadRequest, Code: "invalid_argument", Message: "the body is not a GitHub event: " + err.Error()}.Write(w)
		return
	}
	var keys []string
	for _, u := range []string{p.Repository.CloneURL, p.Repository.HTMLURL, p.Repository.SSHURL} {
		if n, err := git.NormalizeURL(u); u != "" && err == nil && !slices.Contains(keys, n.IdentityKey) {
			keys = append(keys, n.IdentityKey)
		}
	}
	if len(keys) == 0 {
		protocol.Problem{Status: http.StatusBadRequest, Code: "invalid_argument", Message: "the event names no repository URL"}.Write(w)
		return
	}
	j, err := s.sync.Pushed(r.Context(), syncer.TriggerWebhook, keys...)
	switch {
	case errors.Is(err, syncer.ErrNotFound):
		answerHook(w, hookAnswer{Status: "ignored", Reason: "the lake does not hold " + p.Repository.FullName})
		return
	case err != nil:
		s.logger.Warn().Err(err).Str("repository", p.Repository.FullName).Msg("webhook: the sync was not queued")
		protocol.FromError(StatusOf(err)).Write(w)
		return
	}
	s.logger.Info().Str("event", event).Str("job", j.ID).Str("repository", j.RepoName).Msg("webhook: sync queued")
	answerHook(w, hookAnswer{Status: "queued", Job: j.ID, Repository: j.RepoName})
}

// signed checks a GitHub signature header, "sha256=<hex of HMAC-SHA256(secret, body)>".
func signed(secret, body []byte, header string) bool {
	got, ok := strings.CutPrefix(header, "sha256=")
	if !ok {
		return false
	}
	sum, err := hex.DecodeString(got)
	if err != nil {
		return false
	}
	m := hmac.New(sha256.New, secret)
	_, _ = m.Write(body)
	return hmac.Equal(sum, m.Sum(nil))
}

func answerHook(w http.ResponseWriter, a hookAnswer) {
	b, _ := json.Marshal(a)
	code := http.StatusAccepted
	if a.Status == "ignored" {
		code = http.StatusOK
	}
	protocol.WriteJSON(w, code, b)
}

package debug

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/inorbithr/ahto/src/internal/loopback"
	"github.com/inorbithr/ahto/src/nodestats"
)

// Ingest is the remote write-only intake (atlas/rfc/0021, 2026-12-04). It is the same
// receiver as the loopback one, so spans, logs and site tables take the same path into the
// same store, but on its own listener, with a shared token, and with the write routes only:
// reading stays behind the debug service, which a gateway open to remote clients keeps
// closed. It is off unless debug.ingest.listen is set.
type Ingest struct {
	// Listen is the host:port the intake binds, for example 0.0.0.0:4318. The intake always
	// needs a token, on any address. Empty turns the intake off.
	Listen string `yaml:"listen"`
	// TokenFile is a file holding the shared token. The token is never written in the
	// config, so it cannot reach a log, a settings page or a chart's ConfigMap.
	TokenFile string `yaml:"token_file"`
	// TokenEnv is the NAME of an environment variable holding the token.
	TokenEnv string `yaml:"token_env"`
	// Alert401PerMinute is the 401 count in one minute above which the gateway logs a
	// warning (once per minute) and node stats report alerting. Zero is DefaultAlert401.
	Alert401PerMinute int `yaml:"alert_401_per_minute"`
}

// DefaultAlert401 is Alert401PerMinute when it is zero: a wrong token on a few senders at
// restart stays under it, a scan or a guess does not.
const DefaultAlert401 = 30

// On says whether the remote intake is asked for.
func (i Ingest) On() bool { return i.Listen != "" }

// validate reports what is wrong with the intake's settings.
func (i Ingest) validate() error {
	if !i.On() {
		if i.TokenFile != "" || i.TokenEnv != "" {
			return errors.New("debug.ingest.token_file and token_env are set but debug.ingest.listen is empty")
		}
		return nil
	}
	if _, _, err := net.SplitHostPort(i.Listen); err != nil {
		return fmt.Errorf("debug.ingest.listen %q is not host:port: %w", i.Listen, err)
	}
	if i.Alert401PerMinute < 0 {
		return errors.New("debug.ingest.alert_401_per_minute cannot be negative")
	}
	if (i.TokenFile == "") == (i.TokenEnv == "") {
		return errors.New("debug.ingest needs exactly one of token_file and token_env (the token itself never goes in the config)")
	}
	return nil
}

// minToken is the shortest shared token taken, in bytes.
const minToken = 16

// Token reads the shared token. It errors when the file or variable is missing, empty or
// shorter than minToken bytes; the error names the file or variable, never the value.
func (i Ingest) Token() (string, error) {
	var tok string
	switch {
	case i.TokenFile != "":
		b, err := os.ReadFile(i.TokenFile)
		if err != nil {
			return "", fmt.Errorf("debug.ingest.token_file: %w", err)
		}
		tok = strings.TrimSpace(string(b))
	case i.TokenEnv != "":
		tok = strings.TrimSpace(os.Getenv(i.TokenEnv))
	}
	if len(tok) < minToken {
		src := "the file " + i.TokenFile
		if i.TokenEnv != "" {
			src = "the environment variable " + i.TokenEnv
		}
		return "", fmt.Errorf("the debug ingest token in %s is empty or shorter than %d bytes", src, minToken)
	}
	return tok, nil
}

// IngestStats counts what the intake did, by route (issue #785): exports accepted, requests
// answered 401, and requests that passed the token but failed. It also keeps the 401s of the
// current minute for the alert. Node stats (nodestats.Body.Ingest) read it.
type IngestStats struct {
	mu     sync.Mutex
	routes map[string]*nodestats.IngestRoute
	// window is the minute the 401 count belongs to; alerted says the warning was logged.
	window  time.Time
	unauth  int
	alerted bool
	limit   int
	now     func() time.Time
}

// intakeStats is the process's intake counters; one intake runs per process.
var intakeStats = &IngestStats{}

// IntakeStats returns the counters of the process's remote intake, for node stats.
func IntakeStats() *IngestStats { return intakeStats }

// route names a request path for counting. A path outside the three write routes is
// "other", so a scan cannot grow the map.
func route(path string) string {
	switch path {
	case "/v1/traces", "/v1/logs", "/v1/sites":
		return path
	}
	return "other"
}

func (s *IngestStats) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *IngestStats) count(path string, status int, sender bool) {
	r := route(path)
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.routes[r]
	if c == nil {
		if s.routes == nil {
			s.routes = map[string]*nodestats.IngestRoute{}
		}
		c = &nodestats.IngestRoute{}
		s.routes[r] = c
	}
	switch {
	case status == http.StatusUnauthorized:
		c.Unauthorized++
		s.unauthLocked()
	case status < 400:
		c.Accepted++
		if sender {
			c.AcceptedSender++
		} else {
			c.AcceptedShared++
		}
	default:
		c.Failed++
	}
}

// unauthLocked adds a 401 to the minute and logs the alert the first time the minute passes
// the limit.
func (s *IngestStats) unauthLocked() {
	now := s.clock()
	if now.Sub(s.window) >= time.Minute {
		s.window, s.unauth, s.alerted = now, 0, false
	}
	s.unauth++
	limit := s.limit
	if limit <= 0 {
		limit = DefaultAlert401
	}
	if s.unauth > limit && !s.alerted {
		s.alerted = true
		log.Warn().Int("unauthorized_last_minute", s.unauth).Int("limit", limit).
			Msg("debug ingest: 401 rate above the limit; a token may be wrong, leaked or scanned")
	}
}

// Snapshot answers the counters; nil when the intake has taken no request.
func (s *IngestStats) Snapshot() *nodestats.Ingest {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.routes == nil {
		return nil
	}
	out := &nodestats.Ingest{Routes: make(map[string]nodestats.IngestRoute, len(s.routes)), AlertPerMinute: s.limit}
	if out.AlertPerMinute <= 0 {
		out.AlertPerMinute = DefaultAlert401
	}
	for k, v := range s.routes {
		out.Routes[k] = *v
	}
	if s.clock().Sub(s.window) < time.Minute {
		out.Unauthorized1m = s.unauth
		out.Alerting = s.alerted
	}
	return out
}

// statusWriter keeps the status the handler wrote.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(c int) { w.status = c; w.ResponseWriter.WriteHeader(c) }

// IngestHandler is the remote intake: POST /v1/traces, /v1/logs and /v1/sites, each needing
// the shared token, or a sender token when sender says yes, as `Authorization: Bearer <token>`. No other route exists on it, so the probe
// list and every read stay out of reach. Every request is counted in IntakeStats.
func (st *Store) IngestHandler(token string, sender func(string) bool) http.Handler {
	return st.ingestHandler(token, intakeStats, sender)
}

func (st *Store) ingestHandler(token string, stats *IngestStats, sender func(string) bool) http.Handler {
	o := otlp{st: st, remote: true}
	want := sha256.Sum256([]byte(token))
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/traces", o.traces)
	mux.HandleFunc("POST /v1/logs", o.logs)
	mux.HandleFunc("POST /v1/sites", o.sites)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		sum := sha256.Sum256([]byte(got))
		shared := subtle.ConstantTimeCompare(sum[:], want[:]) == 1
		if !ok || (!shared && (sender == nil || !strings.HasPrefix(got, TokenPrefix) || !sender(got))) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="ahto-ingest"`)
			http.Error(w, "the ingest token is missing or wrong", http.StatusUnauthorized)
			stats.count(r.URL.Path, http.StatusUnauthorized, false)
			return
		}
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		mux.ServeHTTP(sw, r)
		stats.count(r.URL.Path, sw.status, !shared)
	})
}

// ListenIngest opens the remote intake on in.Listen until ctx ends and answers the address.
// Any address is taken because the token guards it. The caller reads the token once
// (Ingest.Token) and passes it in. sender, when not nil, also accepts a per-sender token
// (VerifyToken) next to the shared one.
func (st *Store) ListenIngest(ctx context.Context, in Ingest, token string, sender func(string) bool) (string, error) {
	if err := in.validate(); err != nil {
		return "", err
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", in.Listen)
	if err != nil {
		return "", fmt.Errorf("debug.ingest.listen: %w", err)
	}
	intakeStats.mu.Lock()
	intakeStats.limit = in.Alert401PerMinute
	intakeStats.mu.Unlock()
	return loopback.Run(ctx, ln, st.IngestHandler(token, sender), time.Minute), nil
}

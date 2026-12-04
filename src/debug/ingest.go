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
}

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

// IngestHandler is the remote intake: POST /v1/traces, /v1/logs and /v1/sites, each needing
// the token as `Authorization: Bearer <token>`. No other route exists on it, so the probe
// list and every read stay out of reach.
func (st *Store) IngestHandler(token string) http.Handler {
	o := otlp{st: st, remote: true}
	want := sha256.Sum256([]byte(token))
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/traces", o.traces)
	mux.HandleFunc("POST /v1/logs", o.logs)
	mux.HandleFunc("POST /v1/sites", o.sites)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		sum := sha256.Sum256([]byte(got))
		if !ok || subtle.ConstantTimeCompare(sum[:], want[:]) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="ahto-ingest"`)
			http.Error(w, "the ingest token is missing or wrong", http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// ListenIngest opens the remote intake on in.Listen until ctx ends and answers the address.
// Any address is taken because the token guards it. The caller reads the token once
// (Ingest.Token) and passes it in.
func (st *Store) ListenIngest(ctx context.Context, in Ingest, token string) (string, error) {
	if err := in.validate(); err != nil {
		return "", err
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", in.Listen)
	if err != nil {
		return "", fmt.Errorf("debug.ingest.listen: %w", err)
	}
	return serve(ctx, ln, st.IngestHandler(token)), nil
}

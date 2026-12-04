package cli

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"

	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/queryservice"
)

// QueryServiceCommand returns the "query-service" command: the SQL of `ahto query` over
// Arrow Flight SQL, from the lake (atlas/prd/0011, item 4: the DuckDB service of ahto-light).
func QueryServiceCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "query-service",
		Usage: "serve SQL over the lake with Arrow Flight SQL (DuckDB behind gRPC)",
		Description: "Runs the SQL of `ahto query` (one read-only SELECT over the lake, cut to a row limit, email addresses hidden, the engine locked down) behind Arrow Flight SQL, so a Flight SQL client (ADBC, JDBC, the Go and Python Arrow clients) reads the lake over the network. " +
			"The lake is read from lake.dir (a mounted path) and a new manifest is picked up within a second, as the gateway does. " +
			"It listens on loopback. Another address needs a token (--token-file or AHTO_QUERY_SERVICE_TOKEN, sent as `authorization: Bearer <token>`), and a TLS certificate (--tls-cert and --tls-key) or a TLS proxy in front of it. " +
			"--check asks a running service on --listen whether it is up, for a container health check.",
		Category: "Start here",
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "listen", Value: queryservice.DefaultListen, Sources: ucli.EnvVars(EnvPrefix + "QUERY_SERVICE_LISTEN"), Usage: "host:port to bind; a non-loopback address needs a token"},
			&ucli.StringFlag{Name: "token-file", Sources: ucli.EnvVars(EnvPrefix + "QUERY_SERVICE_TOKEN_FILE"), Usage: "file that holds the bearer token (the env AHTO_QUERY_SERVICE_TOKEN holds it instead)"},
			&ucli.StringFlag{Name: "tls-cert", Sources: ucli.EnvVars(EnvPrefix + "QUERY_SERVICE_TLS_CERT"), Usage: "PEM certificate chain; with --tls-key the listener is TLS"},
			&ucli.StringFlag{Name: "tls-key", Sources: ucli.EnvVars(EnvPrefix + "QUERY_SERVICE_TLS_KEY"), Usage: "PEM private key of --tls-cert"},
			&ucli.IntFlag{Name: "rows", Sources: ucli.EnvVars(EnvPrefix + "QUERY_SERVICE_ROWS"), Usage: "rows one query returns at most (0: the gateway default, 1000; the most is 100000)"},
			&ucli.BoolFlag{Name: "check", Usage: "ask the service on --listen whether it is serving, exit 0 when it is (the container health check)"},
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			listen := cmd.String("listen")
			tlsConf, err := queryServiceTLS(cmd.String("tls-cert"), cmd.String("tls-key"))
			if err != nil {
				return err
			}
			if cmd.Bool("check") {
				return queryservice.Health(ctx, listen, tlsConf != nil)
			}
			token, err := queryServiceToken(cmd.String("token-file"))
			if err != nil {
				return err
			}
			if err := queryservice.Check(listen, token); err != nil {
				return err
			}
			cfg, _ := config.FromContext[Settings](ctx)
			svc, err := queryservice.New(ctx, queryservice.Options{Lake: cfg.Lake, Token: token, TLS: tlsConf, Rows: cmd.Int("rows")})
			if err != nil {
				return err
			}
			lis, err := (&net.ListenConfig{}).Listen(ctx, "tcp", listen)
			if err != nil {
				svc.Close()
				return err
			}
			if queryservice.ClearToken(lis.Addr().String(), token, tlsConf != nil) {
				log.Warn().Str("addr", lis.Addr().String()).Msg("query-service: the bearer token travels in clear text: the listener is not loopback and TLS is off; set --tls-cert and --tls-key, or put a TLS proxy in front")
			}
			scheme := "grpc"
			if tlsConf != nil {
				scheme = "grpc+tls"
			}
			log.Info().Str("addr", lis.Addr().String()).Str("scheme", scheme).Bool("token", token != "").Msg("query-service: serving Arrow Flight SQL")
			if e := svc.LastError(); e != "" {
				log.Warn().Str("reason", e).Msg("query-service: the lake is not readable yet; calls answer UNAVAILABLE until it is")
			}
			return svc.Serve(ctx, lis)
		},
	}
}

// queryServiceToken is the bearer token: the file, else AHTO_QUERY_SERVICE_TOKEN, else none.
func queryServiceToken(file string) (string, error) {
	if file != "" {
		b, err := os.ReadFile(file) //nolint:gosec // the operator names it
		if err != nil {
			return "", fmt.Errorf("query-service: token file: %w", err)
		}
		t := strings.TrimSpace(string(b))
		if t == "" {
			return "", errors.New("query-service: the token file is empty")
		}
		return t, nil
	}
	return strings.TrimSpace(os.Getenv(EnvPrefix + "QUERY_SERVICE_TOKEN")), nil
}

func queryServiceTLS(certFile, keyFile string) (*tls.Config, error) {
	t := protocol.TLS{CertFile: certFile, KeyFile: keyFile}
	if err := t.Validate(); err != nil {
		return nil, fmt.Errorf("query-service: --tls-cert and --tls-key: %w", err)
	}
	if !t.On() {
		return nil, nil
	}
	c, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("query-service: tls: %w", err)
	}
	return queryservice.ServerTLS(c), nil
}

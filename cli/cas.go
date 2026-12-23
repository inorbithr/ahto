package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/cas"
	"github.com/inorbithr/ahto/src/cas/gocacheprog"
)

// envCASDir names the store directory of "cas".
const envCASDir = EnvPrefix + "CAS_DIR"

// CasCommand is `ahto cas`: the content-addressed store (atlas/rfc/0013). Phase 1 has the
// local tier and one subcommand, the Go build cache helper. It does nothing unless run,
// and `ahto serve` does not use it.
func CasCommand() *ucli.Command {
	return &ucli.Command{
		Name:     "cas",
		Usage:    "a content-addressed store, and a Go build cache on it",
		Category: "Tools",
		Commands: []*ucli.Command{
			{
				Name:        "gocacheprog",
				Usage:       "serve the store to go build as its GOCACHEPROG",
				Description: "Run as GOCACHEPROG=\"ahto cas gocacheprog --dir DIR\" go build ./... Stdout carries only the protocol; logs go to stderr.",
				Flags: []ucli.Flag{
					&ucli.StringFlag{Name: "dir", Required: true, Sources: ucli.EnvVars(envCASDir), Usage: "the store directory"},
					&ucli.Int64Flag{Name: "max-bytes", Value: cas.DefaultMaxBytes, Sources: ucli.EnvVars(EnvPrefix + "CAS_MAX_BYTES"), Usage: "evict the least recently used blobs above this many bytes (a starting value, not measured)"},
					&ucli.StringFlag{Name: "stats", Usage: "write the session's counters here as JSON on close"},
				},
				Action: func(ctx context.Context, cmd *ucli.Command) error {
					return casGoCacheProg(ctx, cmd, cmd.Root().Reader, cmd.Root().Writer)
				},
			},
		},
	}
}

func casGoCacheProg(ctx context.Context, cmd *ucli.Command, in io.Reader, out io.Writer) error {
	if in == nil {
		in = os.Stdin
	}
	if out == nil {
		out = os.Stdout
	}
	s, err := cas.Open(cmd.String("dir"), cas.Options{MaxBytes: cmd.Int64("max-bytes")})
	if err != nil {
		return err
	}
	bw := bufio.NewWriter(out)
	st, err := gocacheprog.Serve(ctx, s, in, bw)
	_ = bw.Flush()
	log.Info().Int64("hits", st.Hits).Int64("misses", st.Misses).Int64("puts", st.Puts).
		Int64("put_errors", st.PutErrors).Int64("evictions", st.Store.Evictions).
		Int64("bytes", st.Store.Bytes).Msg("cas: gocacheprog done")
	if p := cmd.String("stats"); p != "" {
		b, jerr := json.MarshalIndent(st, "", "  ")
		if jerr == nil {
			jerr = os.WriteFile(p, b, 0o600)
		}
		if jerr != nil && err == nil {
			err = fmt.Errorf("write stats: %w", jerr)
		}
	}
	return err
}

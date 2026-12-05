package light

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"strings"

	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/internal/loopback"
	"github.com/inorbithr/ahto/src/internal/selectlimits"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/records"
)

// The variables of the client, the same names `ahto query-service` reads
// for its server side.
const (
	EnvAddr      = "AHTO_QUERY_SERVICE_ADDR"
	EnvToken     = "AHTO_QUERY_SERVICE_TOKEN"      //nolint:gosec // the name of a variable
	EnvTokenFile = "AHTO_QUERY_SERVICE_TOKEN_FILE" //nolint:gosec // the name of a variable
	EnvCA        = "AHTO_QUERY_SERVICE_CA"
)

// Token is the bearer token: the file, else AHTO_QUERY_SERVICE_TOKEN, else none.
func Token(file string) (string, error) {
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
	return strings.TrimSpace(os.Getenv(EnvToken)), nil
}

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// WarnPlainToken writes a warning to w when a bearer token goes to a service that is not on
// this host over a connection without TLS: anyone on the path can read it.
func WarnPlainToken(w io.Writer, addr, token string, useTLS bool) {
	if token == "" || useTLS || loopback.Addr(addr) {
		return
	}
	_, _ = fmt.Fprintf(w, "ahto: warning: the token is sent in plain text to %s; use --tls (and --ca) for an address that is not loopback\n", addr)
}

// connFlags are the flags every command that reaches the service takes.
type connFlags struct {
	addr, tokenFile, ca string
	tls                 bool
}

func (c *connFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&c.addr, "service", getenv(EnvAddr, DefaultAddr), "address of `ahto query-service` ("+EnvAddr+")")
	fs.StringVar(&c.tokenFile, "token-file", os.Getenv(EnvTokenFile), "file holding the bearer token ("+EnvToken+" holds it directly)")
	fs.BoolVar(&c.tls, "tls", false, "connect with TLS")
	fs.StringVar(&c.ca, "ca", os.Getenv(EnvCA), "CA certificate file for --tls (default: the system roots)")
}

// dial connects to the service. A token that would travel in plain text to another host
// is warned about on warn.
func (c *connFlags) dial(warn io.Writer) (*Client, error) {
	tok, err := Token(c.tokenFile)
	if err != nil {
		return nil, err
	}
	WarnPlainToken(warn, c.addr, tok, c.tls || c.ca != "")
	return Dial(Options{Addr: c.addr, Token: tok, TLS: c.tls || c.ca != "", CAFile: c.ca})
}

const usage = `ahto (light build: no DuckDB in this binary; SQL runs on an ahto query-service)

Usage:
  ahto query sql [flags] <SQL>     run one read-only SELECT
  ahto query file [flags] <file>   run the SELECT in a file ("-" is stdin)
  ahto serve [flags]               serve MCP and HTTP (source_run_query, source_stream_query,
                                   /arrow/v1/<repo>/query) over the query service
  ahto health [flags]              ask the query service whether it serves (exit 1 if not)
  ahto version

The commands that need the lake in process (crawl, files, blame, ...) are in the full build.
`

// Run is the light command line: args are os.Args.
func Run(ctx context.Context, args []string, version string, stdout, stderr io.Writer) error {
	if len(args) < 2 {
		_, _ = io.WriteString(stderr, usage)
		return errors.New("a command is needed")
	}
	switch args[1] {
	case "version", "--version", "-v":
		_, err := fmt.Fprintf(stdout, "ahto %s (light)\n", version)
		return err
	case "help", "--help", "-h":
		_, err := io.WriteString(stdout, usage)
		return err
	case "query":
		return runQuery(ctx, args[2:], stdout, stderr)
	case "health":
		return runHealth(ctx, args[2:], stdout)
	case "serve":
		return runServe(ctx, args[2:], version, stderr)
	}
	_, _ = io.WriteString(stderr, usage)
	return fmt.Errorf("%q is not in the light build", args[1])
}

func runQuery(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || (args[0] != "sql" && args[0] != "file") {
		return errors.New("query needs sql or file")
	}
	kind := args[0]
	fs := flag.NewFlagSet("query "+kind, flag.ContinueOnError)
	var cf connFlags
	cf.register(fs)
	limit := fs.Int("limit", 0, "most rows to print (0 is the default limit)")
	output := fs.String("output", "text", "text, json, jsonl or csv")
	fs.StringVar(output, "o", "text", "short for --output")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("query %s needs one argument", kind)
	}
	sql := fs.Arg(0)
	if kind == "file" {
		var b []byte
		var err error
		if sql == "-" {
			b, err = io.ReadAll(os.Stdin)
		} else {
			b, err = os.ReadFile(sql) //nolint:gosec // the operator names it
		}
		if err != nil {
			return err
		}
		sql = string(b)
	}
	rows, _, err := selectlimits.Check(*limit, 0)
	if err != nil {
		return err
	}
	cl, err := cf.dial(stderr)
	if err != nil {
		return err
	}
	defer func() { _ = cl.Close() }()
	res, truncated, err := Select(ctx, cl, sql, rows)
	if err != nil {
		return err
	}
	if err := printResult(stdout, *output, res); err != nil {
		return err
	}
	if truncated {
		_, _ = fmt.Fprintf(stderr, "ahto: the answer was cut at %d rows\n", rows)
	}
	return nil
}

// runHealth is the health check of the light build: the query service answers its health
// service (the full build has the same check, `ahto query-service --check`).
func runHealth(ctx context.Context, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("health", flag.ContinueOnError)
	var cf connFlags
	cf.register(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := Health(ctx, Options{Addr: cf.addr, TLS: cf.tls || cf.ca != "", CAFile: cf.ca}); err != nil {
		return err
	}
	_, err := fmt.Fprintf(stdout, "ok: %s serves\n", cf.addr)
	return err
}

func printResult(w io.Writer, format string, res Result) error {
	if records.Text(format) {
		t := records.NewTable(len(res.Rows), res.Columns...)
		for _, row := range res.Rows {
			at := len(t.Cells)
			for _, v := range row {
				t.Cells = append(t.Cells, records.Cell(v))
			}
			t.Rows = append(t.Rows, t.Cells[at:len(t.Cells):len(t.Cells)])
		}
		return records.Write(w, format, nil, nil, t)
	}
	recs := make([]map[string]any, len(res.Rows))
	for r, row := range res.Rows {
		rec := make(map[string]any, len(row))
		for i, v := range row {
			rec[res.Columns[i]] = v
		}
		recs[r] = rec
	}
	return records.Write(w, format, recs, nil, records.Table{})
}

func runServe(ctx context.Context, args []string, version string, stderr io.Writer) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	var cf connFlags
	cf.register(fs)
	listen := fs.String("listen", protocol.DefaultListen, "address for MCP and HTTP (loopback)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cl, err := cf.dial(stderr)
	if err != nil {
		return err
	}
	defer func() { _ = cl.Close() }()
	g, err := NewGateway(ctx, cl, *listen, version, stderr)
	if err != nil {
		return err
	}
	defer g.Close()
	lis, err := (&net.ListenConfig{}).Listen(ctx, "tcp", *listen)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stderr, "ahto: light gateway on http://%s (MCP at /mcp), SQL on %s\n", lis.Addr(), cf.addr)
	return protocol.ServeListener(ctx, g, lis)
}

// NewGateway is the gateway of the light build over sel: the base service and the rpcs in
// Rpcs, on MCP, JSON-RPC, REST, gRPC and the Arrow surface.
func NewGateway(ctx context.Context, sel Selector, listen, version string, logw io.Writer) (*protocol.Gateway, error) {
	svc := NewService(sel)
	local, err := svc.Local()
	if err != nil {
		return nil, err
	}
	st := protocol.Settings{Listen: listen, Rpcs: protocol.Policy{Allow: append([]string{"base.*"}, rpcNames(sel)...)}}
	st.SetDefaults()
	return protocol.New(ctx, st, protocol.Options{
		Version: version, Logger: zerolog.New(logw).With().Timestamp().Logger(),
		Local: []protocol.Local{local}, Surfaces: svc.Surfaces(),
	})
}

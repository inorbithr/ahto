// Package light is ahto-light: the part of ahto that reaches DuckDB over the network
// instead of linking it (atlas/prd/0011, item 4; atlas/studies/0052). It has no cgo and
// no DuckDB, so a build with the tag ahto_light is a static binary that runs on a
// machine without a C toolchain. SQL goes to `ahto query-service`, an Arrow Flight SQL
// server that runs the same read-only guarded path as the gateway's client SQL
// (query.Engine.SelectArrow).
//
// Client is the Flight SQL client; Service is the SourceService of the gateway with
// RunQuery and StreamQuery over it, so the MCP tools source_run_query and
// source_stream_query and /arrow/v1/<repo>/query answer as they do in the full build;
// Run is the command line.
package light

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/flight/flightsql"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
)

// DefaultAddr is where the query service listens unless told otherwise (the default of
// `ahto query-service --listen`; a test keeps them equal).
const DefaultAddr = "127.0.0.1:8815"

// Selector is the narrowest part of the engine a light build needs: one read-only SELECT
// over the lake, its rows handed to a callback in order. *query.Engine satisfies it
// (a test in the full build checks that), and so does Client.
type Selector interface {
	// SelectEach runs sql and calls head once with the column names and types, then fn
	// with each of the first rows rows. truncated is whether sql has more. An error from
	// head or fn stops the query and is returned as it is.
	SelectEach(ctx context.Context, sql string, rows int, head func(cols, types []string) error, fn func(row []any) error) (truncated bool, err error)
}

// ArrowSelector is Selector's Arrow form, for the Arrow surface. The caller releases the
// reader and keeps ctx alive until it has read it.
type ArrowSelector interface {
	SelectArrow(ctx context.Context, sql string, rows int) (array.RecordReader, error)
}

// Options say where the query service is and how to prove who asks.
type Options struct {
	// Addr is host:port of the service. Empty means DefaultAddr.
	Addr string
	// Token is sent as `authorization: Bearer <token>` when set.
	Token string
	// TLS makes the connection TLS, checked against CAFile when set, else against the
	// system roots.
	TLS    bool
	CAFile string
	// SkipVerify skips the certificate check. Only the container health check of a service
	// on this host uses it (`ahto query-service --check`); it is never set from a flag.
	SkipVerify bool
}

// creds are the transport credentials of o: plain, or TLS with the CA (or the system roots).
func (o Options) creds() (grpc.DialOption, error) {
	if !o.TLS {
		return grpc.WithTransportCredentials(insecure.NewCredentials()), nil
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if o.SkipVerify {
		cfg.InsecureSkipVerify = true //nolint:gosec // a health check of the service on this host
	} else if o.CAFile != "" {
		pem, err := os.ReadFile(o.CAFile) //nolint:gosec // the operator names it
		if err != nil {
			return nil, fmt.Errorf("query service: CA file: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("query service: the CA file holds no certificate")
		}
		cfg.RootCAs = pool
	}
	return grpc.WithTransportCredentials(credentials.NewTLS(cfg)), nil
}

// Client is a Flight SQL client of the query service. It is a Selector and an
// ArrowSelector.
type Client struct {
	fc    *flightsql.Client
	token string
}

var (
	_ Selector      = (*Client)(nil)
	_ ArrowSelector = (*Client)(nil)
)

// Dial connects to the service. The connection is lazy: the first query finds out
// whether the service is there.
func Dial(o Options) (*Client, error) {
	if o.Addr == "" {
		o.Addr = DefaultAddr
	}
	creds, err := o.creds()
	if err != nil {
		return nil, err
	}
	fc, err := flightsql.NewClient(o.Addr, nil, nil, creds)
	if err != nil {
		return nil, fmt.Errorf("query service: %w", err)
	}
	return &Client{fc: fc, token: o.Token}, nil
}

// Close ends the connection.
func (c *Client) Close() error { return c.fc.Close() }

// auth puts the token on ctx.
func (c *Client) auth(ctx context.Context) context.Context {
	if c.token == "" {
		return ctx
	}
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+c.token)
}

// SelectArrow runs sql and returns the service's answer as Arrow record batches. The
// service cuts the answer at its own row limit (`ahto query-service --rows`), so rows
// is not sent.
func (c *Client) SelectArrow(ctx context.Context, sql string, _ int) (array.RecordReader, error) {
	ctx = c.auth(ctx)
	info, err := c.fc.Execute(ctx, sql)
	if err != nil {
		return nil, err
	}
	if len(info.Endpoint) == 0 {
		return nil, errors.New("query service: the answer has no endpoint")
	}
	return c.fc.DoGet(ctx, info.Endpoint[0].Ticket)
}

// SelectEach is Selector's method over the service: the rows come from the Arrow batches
// as the service sends them, and the read stops after rows rows.
func (c *Client) SelectEach(ctx context.Context, sql string, rows int, head func(cols, types []string) error, fn func(row []any) error) (bool, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // ends the stream when the read stops early
	rdr, err := c.SelectArrow(ctx, sql, rows)
	if err != nil {
		return false, err
	}
	defer rdr.Release()
	fields := rdr.Schema().Fields()
	cols, types := make([]string, len(fields)), make([]string, len(fields))
	for i, f := range fields {
		cols[i], types[i] = f.Name, f.Type.String()
	}
	if err := head(cols, types); err != nil {
		return false, err
	}
	sent := 0
	for rdr.Next() {
		rec := rdr.RecordBatch()
		for i := range int(rec.NumRows()) {
			if sent == rows {
				return true, nil
			}
			row := make([]any, rec.NumCols())
			for j, col := range rec.Columns() {
				row[j] = Cell(col, i)
			}
			if err := fn(row); err != nil {
				return false, err
			}
			sent++
		}
	}
	return false, rdr.Err()
}

// Result is the columns and rows of a query, as query.Result is.
type Result struct {
	Columns, Types []string
	Rows           [][]any
}

// Select runs sql on s and returns its first rows rows; truncated is whether it has more.
func Select(ctx context.Context, s Selector, sql string, rows int) (res Result, truncated bool, err error) {
	truncated, err = s.SelectEach(ctx, sql, rows, func(cols, types []string) error {
		res.Columns, res.Types = cols, types
		return nil
	}, func(row []any) error {
		res.Rows = append(res.Rows, row)
		return nil
	})
	return res, truncated, err
}

// Cell is value i of col as a Go value of the full build's rows: nil, a bool, an int64, a
// float64, a string, a time.Time or bytes.
// Types that have no JSON form (dates, decimals, lists, structs) are their text.
func Cell(col arrow.Array, i int) any {
	if _, ok := col.(*array.Null); ok || col.IsNull(i) {
		return nil
	}
	switch a := col.(type) {
	case *array.Timestamp:
		return a.Value(i).ToTime(a.DataType().(*arrow.TimestampType).Unit).UTC()
	case *array.Binary:
		return slices.Clone(a.Value(i))
	case *array.Boolean:
		return a.Value(i)
	case *array.Int8:
		return int64(a.Value(i))
	case *array.Int16:
		return int64(a.Value(i))
	case *array.Int32:
		return int64(a.Value(i))
	case *array.Int64:
		return a.Value(i)
	case *array.Uint8:
		return int64(a.Value(i))
	case *array.Uint16:
		return int64(a.Value(i))
	case *array.Uint32:
		return int64(a.Value(i))
	case *array.Uint64:
		if v := a.Value(i); v <= 1<<63-1 {
			return int64(v)
		}
		return fmt.Sprint(a.Value(i))
	case *array.Float32:
		return float64(a.Value(i))
	case *array.Float64:
		return a.Value(i)
	case *array.String:
		return a.Value(i)
	case *array.LargeString:
		return a.Value(i)
	}
	return strings.Clone(col.ValueStr(i))
}

package cli

import (
	"context"
	"encoding/csv"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/flight"
	"github.com/apache/arrow-go/v18/arrow/flight/flightsql"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/light"
	"github.com/inorbithr/ahto/src/queryservice"
)

// startQueryService serves the lake in lakeDir on a free loopback port and returns the address.
func startQueryService(t *testing.T, lakeDir, token string, rows ...int) string {
	t.Helper()
	return startQueryServiceWith(t, lakeDir, token, nil, queryservice.Options{}, rows...)
}

// startQueryServiceWith is startQueryService with a change to the lake settings and the
// options (timeout, version) of the service.
func startQueryServiceWith(t *testing.T, lakeDir, token string, set func(*lake.Settings), opts queryservice.Options, rows ...int) string {
	t.Helper()
	var s lake.Settings
	s.SetDefaults()
	s.Dir = lakeDir
	if set != nil {
		set(&s)
	}
	opts.Lake, opts.Token = s, token
	if len(rows) > 0 {
		opts.Rows = rows[0]
	}
	svc, err := queryservice.New(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- svc.Serve(ctx, lis) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}
	})
	return lis.Addr().String()
}

// flightRows runs sql through a Flight SQL client and returns the header and rows as
// strings, the way `ahto query sql -o csv` prints them.
func flightRows(ctx context.Context, c *flightsql.Client, sql string) ([][]string, error) {
	info, err := c.Execute(ctx, sql)
	if err != nil {
		return nil, err
	}
	rdr, err := c.DoGet(ctx, info.Endpoint[0].Ticket)
	if err != nil {
		return nil, err
	}
	defer rdr.Release()
	var out [][]string
	var head []string
	for _, f := range rdr.Schema().Fields() {
		head = append(head, f.Name)
	}
	out = append(out, head)
	for rdr.Next() {
		rec := rdr.RecordBatch()
		for i := 0; i < int(rec.NumRows()); i++ {
			row := make([]string, rec.NumCols())
			for j, col := range rec.Columns() {
				row[j] = col.ValueStr(i)
			}
			out = append(out, row)
		}
	}
	return out, rdr.Err()
}

// A Flight SQL client gets the rows `ahto query` prints for a fixed set of statements, a
// write and a call without the token are refused, and the health check answers.
func TestQueryServiceFlightSQL(t *testing.T) {
	ahto, lakeDir, _ := lakeCLI(t)
	const token = "s3cret"
	addr := startQueryService(t, lakeDir, token)

	cl, err := flightsql.NewClient(addr, nil, nil, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cl.Close() }()
	authed := metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+token)

	for _, q := range []string{
		"SELECT count(*) AS n FROM commits",
		"SELECT commit_oid, parent_count FROM commits ORDER BY commit_oid",
		"SELECT count(*) AS n, min(parent_count) AS lo FROM commits WHERE parent_count > 0",
		"SELECT 1 AS one, 'x' AS s",
	} {
		want, err := csv.NewReader(strings.NewReader(ahto("query", "sql", "-o", "csv", q))).ReadAll()
		if err != nil {
			t.Fatal(err)
		}
		got, err := flightRows(authed, cl, q)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		if len(want) < 2 || len(got) != len(want) {
			t.Fatalf("%s: got %d lines, want %d", q, len(got), len(want))
		}
		for i := range want {
			if strings.Join(got[i], ",") != strings.Join(want[i], ",") {
				t.Errorf("%s line %d: got %v, want %v", q, i, got[i], want[i])
			}
		}
	}

	for _, bad := range []string{"DROP TABLE commits", "SELECT 1; SELECT 2", "SELECT * FROM nope_table"} {
		if _, err := cl.Execute(authed, bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	if _, err := cl.Execute(t.Context(), "SELECT 1"); status.Code(err) != codes.Unauthenticated {
		t.Errorf("no token: %v, want Unauthenticated", err)
	}
	wrong := metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer nope")
	if _, err := cl.Execute(wrong, "SELECT 1"); status.Code(err) != codes.Unauthenticated {
		t.Errorf("wrong token: %v, want Unauthenticated", err)
	}
	if err := light.Health(t.Context(), light.Options{Addr: addr}); err != nil {
		t.Errorf("health: %v", err)
	}
}

// A generic Flight SQL tool browses the lake: catalogs, schemas, table types and tables
// (filtered, and with their Arrow schemas), the same tables `ahto query` can read.
func TestQueryServiceMetadata(t *testing.T) {
	_, lakeDir, _ := lakeCLI(t)
	addr := startQueryService(t, lakeDir, "")
	cl, err := flightsql.NewClient(addr, nil, nil, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cl.Close() }()
	ctx := t.Context()

	rows := func(info *flight.FlightInfo, err error) [][]string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		rdr, err := cl.DoGet(ctx, info.Endpoint[0].Ticket)
		if err != nil {
			t.Fatal(err)
		}
		defer rdr.Release()
		var out [][]string
		for rdr.Next() {
			rec := rdr.RecordBatch()
			for i := 0; i < int(rec.NumRows()); i++ {
				row := make([]string, 0, rec.NumCols())
				for _, col := range rec.Columns() {
					if col.DataType().ID() == arrow.BINARY {
						row = append(row, "<binary>")
						continue
					}
					row = append(row, col.ValueStr(i))
				}
				out = append(out, row)
			}
		}
		if rdr.Err() != nil {
			t.Fatal(rdr.Err())
		}
		return out
	}
	if got := rows(cl.GetCatalogs(ctx)); len(got) != 1 || got[0][0] != queryservice.CatalogName {
		t.Errorf("catalogs = %v", got)
	}
	if got := rows(cl.GetDBSchemas(ctx, &flightsql.GetDBSchemasOpts{})); len(got) != 1 || got[0][1] != queryservice.SchemaName {
		t.Errorf("schemas = %v", got)
	}
	if got := rows(cl.GetDBSchemas(ctx, &flightsql.GetDBSchemasOpts{Catalog: new("other")})); len(got) != 0 {
		t.Errorf("schemas of another catalog = %v", got)
	}
	if got := rows(cl.GetTableTypes(ctx)); len(got) != 1 || got[0][0] != queryservice.TableType {
		t.Errorf("table types = %v", got)
	}
	all := rows(cl.GetTables(ctx, &flightsql.GetTablesOpts{}))
	names := map[string]bool{}
	for _, r := range all {
		names[r[2]] = true
	}
	for _, want := range lake.Tables {
		if !names[want] {
			t.Errorf("table %s is not listed", want)
		}
	}
	if got := rows(cl.GetTables(ctx, &flightsql.GetTablesOpts{TableNameFilterPattern: new("commit%")})); len(got) < 1 {
		t.Errorf("commit%% matched %v", got)
	} else {
		for _, r := range got {
			if !strings.HasPrefix(r[2], "commit") {
				t.Errorf("commit%% matched %v", r)
			}
		}
	}
	if got := rows(cl.GetTables(ctx, &flightsql.GetTablesOpts{TableTypes: []string{"VIEW"}})); len(got) != 0 {
		t.Errorf("VIEW tables = %v", got)
	}

	// SqlInfo names the server and its version; the key calls and the XDBC types answer
	// an empty set instead of Unimplemented.
	si := rows(cl.GetSqlInfo(ctx, []flightsql.SqlInfo{flightsql.SqlInfoFlightSqlServerName, flightsql.SqlInfoFlightSqlServerVersion}))
	if len(si) != 2 || !strings.Contains(si[0][1], "ahto") || si[1][1] == "" {
		t.Errorf("sql info = %v", si)
	}
	ref := flightsql.TableRef{Table: "commits"}
	for name, got := range map[string][][]string{
		"primary keys":  rows(cl.GetPrimaryKeys(ctx, ref)),
		"exported keys": rows(cl.GetExportedKeys(ctx, ref)),
		"imported keys": rows(cl.GetImportedKeys(ctx, ref)),
		"cross keys":    rows(cl.GetCrossReference(ctx, ref, flightsql.TableRef{Table: "files"})),
	} {
		if len(got) != 0 {
			t.Errorf("%s = %v, want none", name, got)
		}
	}
	// The XDBC types are the DuckDB types of the lake; data_type 12 is VARCHAR (#839).
	if got := rows(cl.GetXdbcTypeInfo(ctx, nil)); len(got) != 8 {
		t.Errorf("xdbc types = %d rows, want 8", len(got))
	}
	if got := rows(cl.GetXdbcTypeInfo(ctx, new(int32(12)))); len(got) != 1 || got[0][0] != "VARCHAR" {
		t.Errorf("xdbc type 12 = %v, want VARCHAR", got)
	}

	if got := rows(cl.GetTables(ctx, &flightsql.GetTablesOpts{IncludeSchema: true})); len(got) != len(all) {
		t.Errorf("include_schema listed %d tables, want %d", len(got), len(all))
	}
	// With include_schema the Arrow schema of a table lists the columns SELECT * returns.
	info, err := cl.GetTables(ctx, &flightsql.GetTablesOpts{TableNameFilterPattern: new("commits"), IncludeSchema: true})
	if err != nil {
		t.Fatal(err)
	}
	rdr, err := cl.DoGet(ctx, info.Endpoint[0].Ticket)
	if err != nil {
		t.Fatal(err)
	}
	defer rdr.Release()
	if !rdr.Next() || rdr.RecordBatch().NumRows() != 1 {
		t.Fatalf("no commits row: %v", rdr.Err())
	}
	raw := rdr.RecordBatch().Column(4).(*array.Binary).Value(0)
	sch, err := flight.DeserializeSchema(raw, memory.DefaultAllocator)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := sch.FieldsByName("commit_oid"); !ok {
		t.Errorf("commits schema = %v", sch)
	}
}

// A new manifest is picked up while the service runs.
func TestQueryServicePicksUpManifest(t *testing.T) {
	ahto, lakeDir, work := lakeCLI(t)
	addr := startQueryService(t, lakeDir, "")
	cl, err := flightsql.NewClient(addr, nil, nil, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cl.Close() }()
	count := func() string {
		rows, err := flightRows(t.Context(), cl, "SELECT count(*) AS n FROM crawl_runs")
		if err != nil {
			t.Fatal(err)
		}
		return rows[1][0]
	}
	before := count()
	ahto("crawl", "--all-branches", "--tag", "*", work)
	deadline := time.Now().Add(15 * time.Second)
	for count() == before {
		if time.Now().After(deadline) {
			t.Fatalf("crawl_runs stayed at %s after a new crawl", before)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// The command refuses a non-loopback address with no token, before it opens anything.
func TestQueryServiceRefusesOpenListen(t *testing.T) {
	t.Setenv(EnvPrefix+"QUERY_SERVICE_TOKEN", "")
	_, err := runCLI(t, "", "--lake", t.TempDir(), "query-service", "--listen", "0.0.0.0:0")
	if err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("err = %v", err)
	}
	_, err = runCLI(t, "", "query-service", "--tls-cert", "x")
	if err == nil || !strings.Contains(err.Error(), "go together") {
		t.Fatalf("err = %v", err)
	}
}

// Each Flight SQL query runs in a query worker (src/source/isolate.go): a query past its
// time or memory cap ends its own worker alone, the answer says why, and the next query
// is answered.
func TestQueryServiceIsolation(t *testing.T) {
	_, lakeDir, _ := lakeCLI(t)
	addr := startQueryServiceWith(t, lakeDir, "", func(s *lake.Settings) { s.Limits.QueryMemory = "200MB" },
		queryservice.Options{Timeout: 2 * time.Second})
	cl, err := flightsql.NewClient(addr, nil, nil, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cl.Close() }()
	ok := func(when string) {
		t.Helper()
		got, err := flightRows(t.Context(), cl, "SELECT 1 AS one")
		if err != nil || len(got) != 2 {
			t.Fatalf("%s: %v %v", when, got, err)
		}
	}
	ok("before")
	start := time.Now()
	_, err = flightRows(t.Context(), cl, "SELECT sum(a.range * b.range) FROM range(100000000) a, range(1000000) b")
	if err == nil {
		t.Fatal("the runaway query was answered")
	}
	if took := time.Since(start); took > 30*time.Second {
		t.Errorf("runaway query took %s, want about its 2s timeout", took)
	}
	ok("after the time cap")
	_, err = flightRows(t.Context(), cl, "SELECT len(list(range)) FROM range(300000000)")
	if err == nil {
		t.Fatal("the query past the memory cap was answered")
	}
	if status.Code(err) != codes.ResourceExhausted {
		t.Errorf("memory cap: %v, want ResourceExhausted", err)
	}
	t.Logf("memory cap: %v", err)
	ok("after the memory cap")
}

// A client that plans statements and never fetches them is stopped at one slot fewer than
// the service has, so another client still plans and fetches (#809). A peer is a host, so
// the second client dials from another loopback address (every 127.x.x.x is this host on
// Linux; the test skips where it is not).
func TestQueryServiceParkedStatementsLeaveASlot(t *testing.T) {
	_, lakeDir, _ := lakeCLI(t)
	addr := startQueryService(t, lakeDir, "")
	dial := func(from string) *flightsql.Client {
		d := &net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(from)}}
		cl, err := flightsql.NewClient(addr, nil, nil, grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithContextDialer(func(ctx context.Context, a string) (net.Conn, error) { return d.DialContext(ctx, "tcp", a) }))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cl.Close() })
		return cl
	}
	const q = "SELECT count(*) AS n FROM commits"
	lazy, other := dial("127.0.0.1"), dial("127.0.0.2")
	if _, err := flightRows(t.Context(), other, q); err != nil {
		t.Skipf("no second loopback address here: %v", err)
	}
	var planned int
	for i := 0; i < 10; i++ {
		if _, err := lazy.Execute(t.Context(), q); err != nil {
			if status.Code(err) != codes.ResourceExhausted {
				t.Fatalf("plan %d: %v", i, err)
			}
			break
		}
		planned++
	}
	if planned != 3 { // the default 4 slots, less one
		t.Fatalf("one client parked %d statements, want 3", planned)
	}
	rows, err := flightRows(t.Context(), other, q)
	if err != nil || len(rows) != 2 {
		t.Fatalf("another client: %v %v", rows, err)
	}
	// The client that parked three is still held at three.
	info, err := lazy.Execute(t.Context(), q)
	if status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("a fourth plan: %v %v", info, err)
	}
}

// A Flight SQL client reaches a service that runs elsewhere, as the Helm smoke does
// (scripts/deploy-check.sh helm-kind with AHTO_QUERY_SMOKE=1, through a port-forward): the
// commits of its lake are counted, and a call without the token is refused. It is skipped
// unless AHTO_QUERY_ADDR is set; AHTO_QUERY_TOKEN is the bearer token.
func TestQueryServiceRemote(t *testing.T) {
	addr := os.Getenv("AHTO_QUERY_ADDR")
	if addr == "" {
		t.Skip("set AHTO_QUERY_ADDR (and AHTO_QUERY_TOKEN) to query a running service")
	}
	cl, err := flightsql.NewClient(addr, nil, nil, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cl.Close() }()
	authed := metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+os.Getenv("AHTO_QUERY_TOKEN"))
	rows, err := flightRows(authed, cl, "SELECT count(*) AS n FROM commits")
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(rows[1][0])
	if err != nil || n < 1 {
		t.Fatalf("commits: %v", rows)
	}
	t.Logf("commits in the served lake: %d", n)
	if _, err := cl.Execute(t.Context(), "SELECT 1"); status.Code(err) != codes.Unauthenticated {
		t.Errorf("no token: %v, want Unauthenticated", err)
	}
}

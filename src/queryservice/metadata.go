package queryservice

import (
	"context"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/flight"
	"github.com/apache/arrow-go/v18/arrow/flight/flightsql"
	"github.com/apache/arrow-go/v18/arrow/flight/flightsql/schema_ref"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/source"
)

// What a generic Flight SQL tool sees when it browses the lake: one catalog with one
// schema, and a table for each table of the lake and each derived table of the engine
// (lake.Tables, query.Engine.Derived: the list the workbench's GetSchema shows).
const (
	CatalogName = "ahto"
	SchemaName  = "main"
	TableType   = "TABLE"
)

// The metadata calls hold no state: the ticket of an answer is the command itself, and
// DoGet builds the rows again, so nothing waits in the pending map and no slot is held.
func metaInfo(desc *flight.FlightDescriptor, sch *arrow.Schema) *flight.FlightInfo {
	return &flight.FlightInfo{
		Schema:           flight.SerializeSchema(sch, memory.DefaultAllocator),
		FlightDescriptor: desc,
		Endpoint:         []*flight.FlightEndpoint{{Ticket: &flight.Ticket{Ticket: desc.Cmd}}},
		TotalRecords:     -1,
		TotalBytes:       -1,
	}
}

// oneBatch is the stream of a single record batch.
func oneBatch(sch *arrow.Schema, fill func(b *array.RecordBuilder)) (*arrow.Schema, <-chan flight.StreamChunk, error) {
	b := array.NewRecordBuilder(memory.DefaultAllocator, sch)
	defer b.Release()
	fill(b)
	rec := b.NewRecordBatch()
	ch := make(chan flight.StreamChunk, 1)
	ch <- flight.StreamChunk{Data: rec}
	close(ch)
	return sch, ch, nil
}

func (s *Service) GetFlightInfoCatalogs(_ context.Context, desc *flight.FlightDescriptor) (*flight.FlightInfo, error) {
	return metaInfo(desc, schema_ref.Catalogs), nil
}

func (s *Service) DoGetCatalogs(context.Context) (*arrow.Schema, <-chan flight.StreamChunk, error) {
	return oneBatch(schema_ref.Catalogs, func(b *array.RecordBuilder) {
		b.Field(0).(*array.StringBuilder).Append(CatalogName)
	})
}

func (s *Service) GetFlightInfoSchemas(_ context.Context, _ flightsql.GetDBSchemas, desc *flight.FlightDescriptor) (*flight.FlightInfo, error) {
	return metaInfo(desc, schema_ref.DBSchemas), nil
}

func (s *Service) DoGetDBSchemas(_ context.Context, c flightsql.GetDBSchemas) (*arrow.Schema, <-chan flight.StreamChunk, error) {
	return oneBatch(schema_ref.DBSchemas, func(b *array.RecordBuilder) {
		if !catalogMatches(c.GetCatalog()) || !likeMatches(c.GetDBSchemaFilterPattern(), SchemaName) {
			return
		}
		b.Field(0).(*array.StringBuilder).Append(CatalogName)
		b.Field(1).(*array.StringBuilder).Append(SchemaName)
	})
}

func (s *Service) GetFlightInfoTableTypes(_ context.Context, desc *flight.FlightDescriptor) (*flight.FlightInfo, error) {
	return metaInfo(desc, schema_ref.TableTypes), nil
}

func (s *Service) DoGetTableTypes(context.Context) (*arrow.Schema, <-chan flight.StreamChunk, error) {
	return oneBatch(schema_ref.TableTypes, func(b *array.RecordBuilder) {
		b.Field(0).(*array.StringBuilder).Append(TableType)
	})
}

func tablesSchema(c flightsql.GetTables) *arrow.Schema {
	if c.GetIncludeSchema() {
		return schema_ref.TablesWithIncludedSchema
	}
	return schema_ref.Tables
}

func (s *Service) GetFlightInfoTables(_ context.Context, c flightsql.GetTables, desc *flight.FlightDescriptor) (*flight.FlightInfo, error) {
	return metaInfo(desc, tablesSchema(c)), nil
}

// DoGetTables lists the tables that pass the filters (lake.TableNames, the list of the
// workbench's schema view). With include_schema it plans SELECT * of each one for its
// columns, in a query worker under a query slot like any statement.
func (s *Service) DoGetTables(ctx context.Context, c flightsql.GetTables) (*arrow.Schema, <-chan flight.StreamChunk, error) {
	sch := tablesSchema(c)
	st, err := s.acquire()
	if err != nil {
		return nil, nil, err
	}
	defer st.users.Done()

	var names []string
	if catalogMatches(c.GetCatalog()) && likeMatches(c.GetDBSchemaFilterPattern(), SchemaName) &&
		(len(c.GetTableTypes()) == 0 || slices.ContainsFunc(c.GetTableTypes(), func(t string) bool { return strings.EqualFold(t, TableType) })) {
		names = lake.TableNames(st.engine.Derived())
		names = slices.DeleteFunc(names, func(n string) bool { return !likeMatches(c.GetTableNameFilterPattern(), n) })
	}
	var schemas [][]byte
	if c.GetIncludeSchema() && len(names) > 0 {
		select {
		case s.slots <- struct{}{}:
			defer func() { <-s.slots }()
		default:
			return nil, nil, status.Error(codes.ResourceExhausted, "too many queries are running; try again in a moment")
		}
		_, timeout, err := query.SelectArgs(s.opts.Rows, s.opts.Timeout)
		if err != nil {
			return nil, nil, s.fail(err)
		}
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		// The same walk as the workbench's schema view (source.WalkTables), each read run
		// in a query worker like any statement (Workers.SelectArrow).
		schemas, err = source.WalkTables(ctx, names, func(ctx context.Context, n string) ([]byte, error) {
			rr, err := s.workers.SelectArrow(ctx, st.engine, "SELECT * FROM "+duckdb.QuoteName(n), 1)
			if err != nil {
				return nil, s.fail(err)
			}
			defer rr.Release()
			return flight.SerializeSchema(rr.Schema(), memory.DefaultAllocator), nil
		})
		if err != nil {
			return nil, nil, err
		}
	}
	return oneBatch(sch, func(b *array.RecordBuilder) {
		for i, n := range names {
			b.Field(0).(*array.StringBuilder).Append(CatalogName)
			b.Field(1).(*array.StringBuilder).Append(SchemaName)
			b.Field(2).(*array.StringBuilder).Append(n)
			b.Field(3).(*array.StringBuilder).Append(TableType)
			if schemas != nil {
				b.Field(4).(*array.BinaryBuilder).Append(schemas[i])
			}
		}
	})
}

// catalogMatches: no catalog in the command means every catalog.
func catalogMatches(c *string) bool { return c == nil || *c == "" || *c == CatalogName }

// likeMatches is the SQL LIKE of a Flight SQL filter pattern (% any run, _ one
// character, \ escapes); no pattern matches everything.
func likeMatches(pattern *string, name string) bool {
	if pattern == nil || *pattern == "" {
		return true
	}
	var re strings.Builder
	re.WriteString("(?s)^")
	p := []rune(*pattern)
	for i := 0; i < len(p); i++ {
		switch p[i] {
		case '%':
			re.WriteString(".*")
		case '_':
			re.WriteString(".")
		case '\\':
			if i+1 < len(p) {
				i++
			}
			re.WriteString(regexp.QuoteMeta(string(p[i])))
		default:
			re.WriteString(regexp.QuoteMeta(string(p[i])))
		}
	}
	re.WriteString("$")
	ok, err := regexp.MatchString(re.String(), name)
	return err == nil && ok
}

// The lake declares no keys, so the key calls answer an empty set with the reference
// schemas; a tool that asks for them gets "none" instead of Unimplemented.
func (s *Service) GetFlightInfoPrimaryKeys(_ context.Context, _ flightsql.TableRef, desc *flight.FlightDescriptor) (*flight.FlightInfo, error) {
	return metaInfo(desc, schema_ref.PrimaryKeys), nil
}

func (s *Service) DoGetPrimaryKeys(context.Context, flightsql.TableRef) (*arrow.Schema, <-chan flight.StreamChunk, error) {
	return oneBatch(schema_ref.PrimaryKeys, func(*array.RecordBuilder) {})
}

func (s *Service) GetFlightInfoExportedKeys(_ context.Context, _ flightsql.TableRef, desc *flight.FlightDescriptor) (*flight.FlightInfo, error) {
	return metaInfo(desc, schema_ref.ExportedKeys), nil
}

func (s *Service) DoGetExportedKeys(context.Context, flightsql.TableRef) (*arrow.Schema, <-chan flight.StreamChunk, error) {
	return oneBatch(schema_ref.ExportedKeys, func(*array.RecordBuilder) {})
}

func (s *Service) GetFlightInfoImportedKeys(_ context.Context, _ flightsql.TableRef, desc *flight.FlightDescriptor) (*flight.FlightInfo, error) {
	return metaInfo(desc, schema_ref.ImportedKeys), nil
}

func (s *Service) DoGetImportedKeys(context.Context, flightsql.TableRef) (*arrow.Schema, <-chan flight.StreamChunk, error) {
	return oneBatch(schema_ref.ImportedKeys, func(*array.RecordBuilder) {})
}

func (s *Service) GetFlightInfoCrossReference(_ context.Context, _ flightsql.CrossTableRef, desc *flight.FlightDescriptor) (*flight.FlightInfo, error) {
	return metaInfo(desc, schema_ref.CrossReference), nil
}

func (s *Service) DoGetCrossReference(context.Context, flightsql.CrossTableRef) (*arrow.Schema, <-chan flight.StreamChunk, error) {
	return oneBatch(schema_ref.CrossReference, func(*array.RecordBuilder) {})
}

// XDBC type info: the lake's tables hold strings, integers, floats, booleans and
// timestamps; a tool uses this for its type picker, and an empty list is a valid answer
// that makes it fall back to Arrow's own types, so it is left empty (follow-up).
func (s *Service) GetFlightInfoXdbcTypeInfo(_ context.Context, _ flightsql.GetXdbcTypeInfo, desc *flight.FlightDescriptor) (*flight.FlightInfo, error) {
	return metaInfo(desc, schema_ref.XdbcTypeInfo), nil
}

// xdbcType is one DuckDB type the lake tables use, as an XDBC type row. dataType is the
// JDBC type code (java.sql.Types); size is the column size (0: none).
type xdbcType struct {
	name        string
	dataType    int32
	size        int32
	quote       bool // text literals: a quote prefix and suffix, case sensitive
	numeric     bool
	radix       int32
	datetimeSub int32
}

// xdbcTypes are the types lake.Columns gives the lake tables (VARCHAR, BLOB, BIGINT,
// INTEGER, SMALLINT, BOOLEAN, DOUBLE) and TIMESTAMP, which derived tables of functions use.
var xdbcTypes = []xdbcType{
	{name: "VARCHAR", dataType: 12, size: math.MaxInt32, quote: true},
	{name: "BLOB", dataType: -3, size: math.MaxInt32},
	{name: "BIGINT", dataType: -5, size: 19, numeric: true, radix: 10},
	{name: "INTEGER", dataType: 4, size: 10, numeric: true, radix: 10},
	{name: "SMALLINT", dataType: 5, size: 5, numeric: true, radix: 10},
	{name: "DOUBLE", dataType: 8, size: 15, numeric: true, radix: 2},
	{name: "BOOLEAN", dataType: 16, size: 1},
	{name: "TIMESTAMP", dataType: 93, size: 29, datetimeSub: 3},
}

// DoGetXdbcTypeInfo lists xdbcTypes, only the one whose data_type is asked for when the
// command names one.
func (s *Service) DoGetXdbcTypeInfo(_ context.Context, c flightsql.GetXdbcTypeInfo) (*arrow.Schema, <-chan flight.StreamChunk, error) {
	return oneBatch(schema_ref.XdbcTypeInfo, func(b *array.RecordBuilder) {
		for _, t := range xdbcTypes {
			if want := c.GetDataType(); want != nil && *want != t.dataType {
				continue
			}
			str := func(i int) *array.StringBuilder { return b.Field(i).(*array.StringBuilder) }
			i32 := func(i int) *array.Int32Builder { return b.Field(i).(*array.Int32Builder) }
			bl := func(i int) *array.BooleanBuilder { return b.Field(i).(*array.BooleanBuilder) }
			str(0).Append(t.name)
			i32(1).Append(t.dataType)
			i32(2).Append(t.size)
			if t.quote {
				str(3).Append("'")
				str(4).Append("'")
			} else {
				str(3).AppendNull()
				str(4).AppendNull()
			}
			b.Field(5).AppendNull()
			i32(6).Append(1) // XDBC_NULLABLE
			bl(7).Append(t.quote)
			i32(8).Append(3) // XDBC_SEARCHABLE: any WHERE clause
			if t.numeric {
				bl(9).Append(false)
			} else {
				bl(9).AppendNull()
			}
			bl(10).Append(false)
			bl(11).Append(false)
			str(12).Append(t.name)
			b.Field(13).AppendNull()
			b.Field(14).AppendNull()
			i32(15).Append(t.dataType)
			if t.datetimeSub != 0 {
				i32(16).Append(t.datetimeSub)
			} else {
				i32(16).AppendNull()
			}
			if t.radix != 0 {
				i32(17).Append(t.radix)
			} else {
				i32(17).AppendNull()
			}
			b.Field(18).AppendNull()
		}
	})
}

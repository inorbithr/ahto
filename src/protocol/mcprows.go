package protocol

import (
	"encoding/base64"
	"encoding/json"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/structpb"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	"github.com/inorbithr/ahto/src/internal/jsonval"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// The messages an MCP answer gives in a shorter form than ToJSON.
var (
	batchMessage = (&functionv1.Batch{}).ProtoReflect().Descriptor().FullName()
	runMessage   = (&functionv1.FunctionRun{}).ProtoReflect().Descriptor().FullName()
)

// mcpJSON is an answer as an MCP tool gives it. An answer with rows in a Batch (the
// answer of function_call and function_test) gives them as source_run_query does: the
// column names in "columns" and each row as a list in "rows", with the values of
// jsonval and a null as null (batchRows leaves out the columns that are all null and the
// nulls that end a row). Its run keeps the id and duration_ms, and the status only when it is not
// "ok"; the whole run is on function_get_run. A model reads every byte of an MCP answer:
// in columns, with int64 values as strings and the whole run, a short answer was two to
// four times the size of the same rows from source_run_query. Any other answer, and every
// answer on the other surfaces, is ToJSON.
func mcpJSON(out proto.Message) ([]byte, error) {
	m := out.ProtoReflect()
	fields := m.Descriptor().Fields()
	rowsField, runField := fields.ByName("rows"), fields.ByName("run")
	if !isMessage(rowsField, batchMessage) {
		return transcode.ToJSON(out)
	}
	if !isMessage(runField, runMessage) {
		runField = nil
	}
	var batch functionv1.Batch
	if err := convert(m.Get(rowsField).Message(), &batch); err != nil {
		return nil, err
	}
	var run *functionv1.FunctionRun
	if runField != nil && m.Has(runField) {
		run = &functionv1.FunctionRun{}
		if err := convert(m.Get(runField).Message(), run); err != nil {
			return nil, err
		}
	}

	// The other fields keep their order and their ToJSON form; rows and run are written
	// in their places.
	rest := proto.Clone(out)
	rest.ProtoReflect().Clear(rowsField)
	if runField != nil {
		rest.ProtoReflect().Clear(runField)
	}
	raw, err := transcode.ToJSON(rest)
	if err != nil {
		return nil, err
	}
	members, ok := objectMembers(raw)
	if !ok {
		return raw, nil
	}
	columns, rows, err := batchRows(&batch)
	if err != nil {
		return nil, err
	}
	answer := make([]member, 0, len(members)+1)
	for _, f := range members {
		switch {
		case f.key == string(rowsField.Name()): // ToJSON writes proto names
			answer = append(answer, member{"columns", columns}, member{f.key, rows})
		case runField != nil && f.key == string(runField.Name()):
			if r := shortRun(run); r != nil {
				answer = append(answer, member{f.key, r})
			}
		default:
			answer = append(answer, f)
		}
	}
	return writeMembers(answer), nil
}

// cellSchema is one cell of a row: any JSON value (a time is an RFC 3339 string, bytes
// are base64, an integer beyond 2^53 is a decimal string, a nested type is an array or an
// object, a null is null).
var cellSchema = map[string]any{"type": []any{"string", "number", "boolean", "null", "array", "object"}}

// rowsSchema is the outputSchema of rows as source_run_query and MCP's function tools
// answer them: a list of lists of cells.
func rowsSchema() map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "array", "items": cellSchema}}
}

// columnsSchema is the column names.
func columnsSchema() map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
}

// mcpRowsSchema is the outputSchema of an answer made from md. A Batch answer (function_call,
// function_test) is rewritten by mcpJSON: rows are a list of lists, "columns" are the names
// and the run keeps only its id, duration_ms and a status that is not "ok". The answer of
// source_run_query (rows of ListValue) gets the same typed rows. Any other message keeps schema.
func mcpRowsSchema(md protoreflect.MessageDescriptor, schema map[string]any) map[string]any {
	fields := md.Fields()
	rowsField, runField := fields.ByName("rows"), fields.ByName("run")
	props, _ := schema["properties"].(map[string]any)
	if !isMessage(rowsField, batchMessage) {
		if rowsField != nil && rowsField.IsList() && rowsField.Message() != nil &&
			rowsField.Message().FullName() == "google.protobuf.ListValue" && props != nil {
			props["rows"] = rowsSchema()
		}
		return schema
	}
	props["columns"] = columnsSchema()
	props["rows"] = rowsSchema()
	if isMessage(runField, runMessage) {
		props["run"] = map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
			"id":          map[string]any{"type": "string", "description": "The run id; function_get_run gives the whole run."},
			"duration_ms": map[string]any{"type": "integer"},
			"status":      map[string]any{"type": "string", "description": `Only when the run is not "ok".`},
		}}
	}
	return schema
}

// isMessage reports whether f is a singular field of the message type name.
func isMessage(f protoreflect.FieldDescriptor, name protoreflect.FullName) bool {
	return f != nil && f.Cardinality() != protoreflect.Repeated && f.Message() != nil && f.Message().FullName() == name
}

// convert copies m, a dynamic or generated message, into to, a generated one of the
// same type.
func convert(m protoreflect.Message, to proto.Message) error {
	b, err := proto.Marshal(m.Interface())
	if err != nil {
		return err
	}
	return proto.Unmarshal(b, to)
}

// batchRows is a Batch as source_run_query answers rows: the column names, and each
// row as a list of JSON values. A null, and a value a column lacks, is null. Two things
// carry no information and are left out: a column that is null in every row (of a batch
// with rows) is not listed, and a row ends after its last value that is not null, so
// a row may be shorter than columns and the cells it lacks are null.
func batchRows(b *functionv1.Batch) (columns, rows []byte, err error) {
	n := int(b.GetRows())
	cells := make([][]*structpb.Value, len(b.GetColumns()))
	var keep []int
	for i, c := range b.GetColumns() {
		cells[i] = make([]*structpb.Value, n)
		used := n == 0
		for r := range n {
			cells[i][r] = cell(c, r)
			if _, null := cells[i][r].GetKind().(*structpb.Value_NullValue); !null {
				used = true
			}
		}
		if used {
			keep = append(keep, i)
		}
	}
	names := &structpb.ListValue{Values: make([]*structpb.Value, len(keep))}
	for k, i := range keep {
		names.Values[k] = structpb.NewStringValue(b.GetColumns()[i].GetName())
	}
	list := &structpb.ListValue{Values: make([]*structpb.Value, n)}
	for r := range n {
		row := &structpb.ListValue{Values: make([]*structpb.Value, len(keep))}
		for k, i := range keep {
			row.Values[k] = cells[i][r]
		}
		for len(row.Values) > 0 {
			if _, null := row.Values[len(row.Values)-1].GetKind().(*structpb.Value_NullValue); !null {
				break
			}
			row.Values = row.Values[:len(row.Values)-1]
		}
		list.Values[r] = structpb.NewListValue(row)
	}
	if columns, err = transcode.ToJSON(names); err != nil {
		return nil, nil, err
	}
	rows, err = transcode.ToJSON(list)
	return columns, rows, err
}

// cell is the value of column c in row r.
func cell(c *functionv1.Column, r int) *structpb.Value {
	if nulls := c.GetNulls(); r < len(nulls) && nulls[r] {
		return structpb.NewNullValue()
	}
	switch c.GetType() {
	case functionv1.ColumnType_COLUMN_TYPE_VARCHAR:
		if v := c.GetStrings(); r < len(v) {
			return structpb.NewStringValue(v[r])
		}
	case functionv1.ColumnType_COLUMN_TYPE_INT32, functionv1.ColumnType_COLUMN_TYPE_INT64:
		if v := c.GetInts(); r < len(v) {
			return jsonval.Int(v[r])
		}
	case functionv1.ColumnType_COLUMN_TYPE_UINT64:
		if v := c.GetUints(); r < len(v) {
			return jsonval.Uint(v[r])
		}
	case functionv1.ColumnType_COLUMN_TYPE_FLOAT64:
		if v := c.GetFloats(); r < len(v) {
			return jsonval.Float(v[r])
		}
	case functionv1.ColumnType_COLUMN_TYPE_BOOLEAN:
		if v := c.GetBools(); r < len(v) {
			return structpb.NewBoolValue(v[r])
		}
	case functionv1.ColumnType_COLUMN_TYPE_BLOB:
		if v := c.GetBlobs(); r < len(v) {
			return structpb.NewStringValue(base64.StdEncoding.EncodeToString(v[r]))
		}
	}
	return structpb.NewNullValue()
}

// shortRun is what an agent needs of a run to follow it up: its id, how long the call
// took in milliseconds (0 for a cached answer; function_get_run keeps the same number),
// and its status when it is not "ok" (the answer's error says why). Nil when that is
// nothing.
func shortRun(run *functionv1.FunctionRun) []byte {
	if run == nil {
		return nil
	}
	short := struct {
		ID         string `json:"id,omitempty"`
		DurationMs *int64 `json:"duration_ms,omitempty"`
		Status     string `json:"status,omitempty"`
	}{ID: run.GetId()}
	if run.GetId() != "" {
		ms := run.GetDurationMs()
		short.DurationMs = &ms
	}
	if run.GetStatus() != "ok" {
		short.Status = run.GetStatus()
	}
	if short.ID == "" && short.Status == "" {
		return nil
	}
	b, _ := json.Marshal(short) // two strings: it cannot fail
	return b
}

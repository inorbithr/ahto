package duckdb

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	driver "github.com/duckdb/duckdb-go/v2"
)

// SQLError is a DuckDB error in its parts. DuckDB gives them as JSON when the
// errors_as_json setting is on (ErrorsAsJSON); otherwise only Kind and Message are
// known and Position is -1.
type SQLError struct {
	// Kind is DuckDB's error type in lower case: "parser", "binder", "catalog",
	// "conversion", "out of range", "invalid input" and so on.
	Kind string
	// Message is DuckDB's message, without the "LINE n:" excerpt it adds as text.
	Message string
	// Position is the byte offset in the statement the error points at, -1 when none;
	// Length is how many bytes it points at, 0 when DuckDB does not say.
	Position, Length int
}

func (e *SQLError) Error() string { return e.Kind + " error: " + e.Message }

// ErrorsAsJSON is the statement that makes DuckDB give its errors in parts.
const ErrorsAsJSON = "SET GLOBAL errors_as_json = true"

// AsSQLError is err as a SQLError when it is DuckDB's.
func AsSQLError(err error) (*SQLError, bool) {
	if se := (*SQLError)(nil); errors.As(err, &se) {
		return se, true
	}
	var de *driver.Error
	if !errors.As(err, &de) {
		return nil, false
	}
	return parseError(de.Msg), true
}

// parseError reads DuckDB's error text: "<Type> Error: {json}", "{json}" or
// "<Type> Error: message\n\nLINE n: ...".
func parseError(msg string) *SQLError {
	out := &SQLError{Message: msg, Position: -1}
	head, rest, typed := strings.Cut(msg, " Error: ")
	if typed && !strings.Contains(head, "\n") {
		out.Kind, out.Message = strings.ToLower(head), rest
	}
	if i := strings.IndexByte(out.Message, '{'); i == 0 {
		var j struct {
			Type     string `json:"exception_type"`    //nolint:tagliatelle // DuckDB's field name
			Message  string `json:"exception_message"` //nolint:tagliatelle // DuckDB's field name
			Position string `json:"position"`
			Location string `json:"location"`
		}
		if json.Unmarshal([]byte(out.Message), &j) == nil && j.Message != "" {
			out.Kind, out.Message = strings.ToLower(j.Type), j.Message
			out.Position, out.Length = Location(j.Position, j.Location)
		}
	}
	if i := strings.Index(out.Message, "\n\nLINE "); i >= 0 {
		out.Message = out.Message[:i]
	}
	if out.Kind == "" {
		out.Kind = "database"
	}
	return out
}

// Location is DuckDB's "position" and "location" ("[start,length]") fields as a byte
// offset and length; -1 and 0 when it gives none.
func Location(position, location string) (int, int) {
	var at, n int
	if _, err := fmt.Sscanf(location, "[%d,%d]", &at, &n); err == nil && at >= 0 {
		return at, max(n, 0)
	}
	if at, err := strconv.Atoi(position); err == nil && at >= 0 {
		return at, 0
	}
	return -1, 0
}

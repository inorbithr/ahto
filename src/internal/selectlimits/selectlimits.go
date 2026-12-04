// Package selectlimits holds the row limits and timeouts of a client's SELECT, the ones
// query.Engine.Select applies and the light build checks before it asks the query service.
// It has no dependency, so the build without DuckDB shares it (atlas/prd/0011, item 4).
package selectlimits

import (
	"fmt"
	"time"
)

// Row limits and the default timeout of Select, for SQL a client sends.
const (
	DefaultRows = 1000
	MaxRows     = 100000
	DefaultTime = 10 * time.Second
	MaxTime     = 60 * time.Second
)

// Check is the row limit (DefaultRows when 0, at most MaxRows) and the timeout
// (DefaultTime when 0, at most MaxTime) of a select. Its error is a message for the client.
func Check(rows int, timeout time.Duration) (int, time.Duration, error) {
	switch {
	case rows < 0 || rows > MaxRows:
		return 0, 0, fmt.Errorf("the row limit is %d; it is between 1 and %d", rows, MaxRows)
	case timeout < 0 || timeout > MaxTime:
		return 0, 0, fmt.Errorf("the timeout is %s; it is at most %s", timeout, MaxTime)
	case rows == 0:
		rows = DefaultRows
	}
	if timeout == 0 {
		timeout = DefaultTime
	}
	return rows, timeout, nil
}

// Package selectlimits holds the row limits and timeouts of a client's SELECT, the ones
// query.Engine.Select applies and the light build checks before it asks the query service.
// It has no dependency, so the build without DuckDB shares it (atlas/prd/0011, item 4).
package selectlimits

import (
	"fmt"
	"net/url"
	"strconv"
	"time"
)

// Row limits and the default timeout of Select, for SQL a client sends.
const (
	DefaultRows = 1000
	MaxRows     = 100000
	DefaultTime = 10 * time.Second
	MaxTime     = 60 * time.Second
)

// CallTimes are the gateway's times (protocol.Local.Times) of the calls that end at the timeout their caller asks for: the
// longest one, and a little for the answer. The usual time of a call is shorter than MaxTime (#2188).
func CallTimes() map[string]time.Duration {
	return map[string]time.Duration{"RunQuery": MaxTime + 5*time.Second}
}

// MaxQueryBytes is the largest SQL a query route reads from a POST body.
const MaxQueryBytes = 1 << 20

// IntParam is the integer query parameter name, 0 when it is absent. Its error is a
// message for the client.
func IntParam(q url.Values, name string) (int, error) {
	v := q.Get(name)
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("%s %q is not a number", name, v)
	}
	return n, nil
}

// DurationParam is the duration query parameter name such as 5s, 0 when it is absent.
// Its error is a message for the client.
func DurationParam(q url.Values, name string) (time.Duration, error) {
	v := q.Get(name)
	if v == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("%s %q is not a duration such as 5s", name, v)
	}
	return d, nil
}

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

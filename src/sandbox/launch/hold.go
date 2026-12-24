package launch

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"
)

// HoldEnv names the variable with the second value of a run's gate (RFC 0061 R25): the
// launcher takes it, and the program never gets it.
const HoldEnv = "AHTO_SANDBOX_HOLD"

// Hold is the launcher's one connection to its run's gate. The gate ends with it: after
// "clear" it frees its port, without it it keeps the port and refuses everything. A nil
// Hold is a run without a gate.
type Hold struct{ conn net.Conn }

// DialHold makes the hold on the gate at proxy, the run's HTTPS_PROXY, with value. The
// gate is on this machine's loopback; nothing else is dialled.
func DialHold(proxy, value string, timeout time.Duration) (*Hold, error) {
	u, err := url.Parse(proxy)
	if err != nil {
		return nil, errors.New("hold: the proxy address cannot be read") // it holds a password
	}
	ip := net.ParseIP(u.Hostname())
	if u.Scheme != "http" || ip == nil || !ip.IsLoopback() || u.Port() == "" {
		return nil, errors.New("hold: the proxy is not an http address on the loopback")
	}
	if value == "" || strings.Trim(value, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_.=") != "" {
		return nil, errors.New("hold: the value is not a token")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	conn, err := new(net.Dialer).DialContext(ctx, "tcp", u.Host) //nolint:gosec // G704: a loopback address, checked above
	if err != nil {
		return nil, fmt.Errorf("hold: %w", err)
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))
	line := ""
	_, err = fmt.Fprintf(conn, "GET /ahto/hold HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\n\r\n", u.Host, value)
	if err == nil {
		line, err = bufio.NewReader(conn).ReadString('\n')
	}
	if err == nil && !strings.HasPrefix(line, "HTTP/1.1 200 ") {
		err = errors.New("the gate refused it")
	}
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("hold: %w", err)
	}
	_ = conn.SetDeadline(time.Time{})
	return &Hold{conn: conn}, nil
}

// End ends the hold. clear says that no process of the run is left.
func (h *Hold) End(clear bool) {
	if h == nil || h.conn == nil {
		return
	}
	if clear {
		_ = h.conn.SetWriteDeadline(time.Now().Add(time.Second))
		_, _ = h.conn.Write([]byte("clear\n"))
	}
	h.Close()
}

// Close ends the hold without a report.
func (h *Hold) Close() {
	if h != nil && h.conn != nil {
		_ = h.conn.Close()
		h.conn = nil
	}
}

package protocol

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"testing/synctest"
	"time"
)

// TestMQTTWriteTime: an answer of the longest size reaches a client on a slow line, however long
// that takes, and a client that takes no more is given up after mqttWriteTime.
func TestMQTTWriteTime(t *testing.T) {
	answer := bytes.Repeat([]byte("answer. "), MaxBodyBytes/8)
	for name, c := range map[string]struct {
		takes int           // how much the client takes before it stops
		want  time.Duration // how long the write takes, at least
		err   error
	}{
		"a slow client":            {takes: len(answer), want: 6 * mqttWriteTime},
		"a client that stops":      {takes: 3 * mqttWritePart, want: mqttWriteTime, err: os.ErrDeadlineExceeded},
		"a client that never took": {want: mqttWriteTime, err: os.ErrDeadlineExceeded},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				server, client := net.Pipe()
				got := make(chan []byte)
				go func() {
					var b []byte
					for len(b) < c.takes {
						time.Sleep(time.Second) // 64 KiB a second
						part := make([]byte, 64<<10)
						n, err := io.ReadFull(client, part)
						if b = append(b, part[:n]...); err != nil {
							break
						}
					}
					got <- b
				}()
				start := time.Now()
				n, err := visitConn{Conn: server}.Write(answer)
				if took := time.Since(start); !errors.Is(err, c.err) || n != c.takes || took < c.want {
					t.Errorf("wrote %d of %d in %s: %v; want %d and %v", n, len(answer), took, err, c.takes, c.err)
				}
				if b := <-got; !bytes.Equal(b, answer[:c.takes]) {
					t.Errorf("the client has %d bytes, or others than were written", len(b))
				}
			})
		})
	}
}

// Package wire is the protocol between ahto on the host and the guest agent inside a
// sandbox, over vsock. Each operation uses its own connection: the host sends one
// Request as a JSON line, and the agent answers with Event lines. A put sends the file's
// bytes raw after the request; a get answers with a "data" event and then the bytes
// raw. Every line is bounded by MaxLine and every file by MaxCopy, on both sides.
package wire

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Ports. The agent listens on AgentPort in the guest. The guest reaches the host's
// egress gate by connecting to host port EgressPort, which the host's vsock forwarder
// maps to the gate. Both are below Firecracker's reserved range.
const (
	AgentPort  uint32 = 52
	EgressPort uint32 = 1027
)

// ProxyAddr is where the agent listens in the guest for the egress proxy: a connection
// there is forwarded to host port EgressPort.
const ProxyAddr = "127.0.0.1:3128"

// Version is the protocol version the hello event names.
const Version = "1"

// Limits.
const (
	// MaxLine bounds one JSON line. Output chunks are ChunkSize, so an event line,
	// base64 and all, stays well below it.
	MaxLine = 1 << 20
	// ChunkSize is the largest output chunk one event carries.
	ChunkSize = 32 << 10
	// MaxCopy bounds the file a put or a get moves.
	MaxCopy = 64 << 20
)

// Ops.
const (
	OpPing = "ping"
	OpExec = "exec"
	OpPut  = "put"
	OpGet  = "get"
	// OpPowerOff asks the guest to power off: the agent answers done, and the guest's
	// init then kills every process, flushes the work disk and ends the VM.
	OpPowerOff = "poweroff"
)

// Request is one operation.
type Request struct {
	Op string `json:"op"`
	// exec
	Argv      []string `json:"argv,omitempty"`
	Env       []string `json:"env,omitempty"`
	Dir       string   `json:"dir,omitempty"`
	UID       uint32   `json:"uid,omitempty"`
	GID       uint32   `json:"gid,omitempty"`
	TimeoutMS int64    `json:"timeout_ms,omitempty"`
	// put and get
	Path string `json:"path,omitempty"`
	Mode uint32 `json:"mode,omitempty"`
	Size int64  `json:"size,omitempty"` // put: the bytes that follow
}

// Event types.
const (
	EvHello  = "hello"  // ping answered; Msg is the version
	EvStart  = "start"  // exec started; PID
	EvStdout = "stdout" // Data
	EvStderr = "stderr" // Data
	EvExit   = "exit"   // exec ended; Code
	EvData   = "data"   // get: Size bytes follow raw
	EvDone   = "done"   // put or poweroff done
	EvError  = "error"  // the operation failed; Msg
)

// Event is one answer line.
type Event struct {
	Seq    uint64 `json:"seq"`
	Type   string `json:"type"`
	TimeNS int64  `json:"t"` // the guest's clock, Unix nanoseconds
	PID    int    `json:"pid,omitempty"`
	Code   int    `json:"code,omitempty"`
	Data   []byte `json:"data,omitempty"`
	Size   int64  `json:"size,omitempty"`
	Msg    string `json:"msg,omitempty"`
}

// ErrLineTooLong is returned for a line over MaxLine.
var ErrLineTooLong = errors.New("wire: line longer than the limit")

// Write sends v as one JSON line.
func Write(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(b) >= MaxLine {
		return ErrLineTooLong
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// Read reads one JSON line into v. It never buffers more than MaxLine bytes of a line.
func Read(r *bufio.Reader, v any) error {
	var line []byte
	for {
		part, err := r.ReadSlice('\n')
		if len(line)+len(part) > MaxLine {
			return ErrLineTooLong
		}
		line = append(line, part...)
		if err == nil {
			break
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err == io.EOF && len(line) > 0 {
			return io.ErrUnexpectedEOF
		}
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("wire: bad line: %w", err)
	}
	return nil
}

// NewReader returns a reader for Read.
func NewReader(r io.Reader) *bufio.Reader { return bufio.NewReaderSize(r, 64<<10) }

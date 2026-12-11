package firecracker

import (
	"bufio"
	"io"

	"github.com/inorbithr/ahto/src/sandbox/wire"
)

// The sandbox host's protocol, between `ahto sandbox host` (root) and a gateway that runs
// as the host's one user (Remote). Each connection to the host's socket starts with one
// hostRequest line, in the guest protocol's line format (wire.Write and wire.Read: JSON,
// unknown fields refused), and the host answers with one hostReply line:
//
//   - info: the host's version. The connection ends.
//   - create: boots a sandbox with the request's sizes and, with egress, a relay instead
//     of a gate. The reply carries its id. The connection is then the sandbox's lease:
//     the gateway sends stop and destroy lines on it, each answered with a reply, and
//     when it ends, for any reason, the host destroys the sandbox.
//   - agent: after the reply, the connection is a byte stream to the guest agent of
//     sandbox id, which speaks the guest protocol (wire.Client) as over vsock.
//   - egress: the connection waits, unanswered, until the guest of sandbox id opens a
//     connection to its egress port; the reply then says so and the connection carries
//     that guest connection's bytes. The gateway runs the egress gate and keeps a few of
//     these waiting per sandbox.
//   - shutdown: the host stops: it destroys every sandbox and removes what it made. It
//     replies once that is done, with an error naming what it could not remove, and
//     exits.
//
// No request names a host path, and an id names only a sandbox this host runs for its
// user, so the user can reach nothing of the host beyond its own sandboxes.
const (
	hostInfo     = "info"
	hostCreate   = "create"
	hostAgent    = "agent"
	hostEgress   = "egress"
	hostShutdown = "shutdown"
	hostStop     = "stop"    // on a lease
	hostDestroy  = "destroy" // on a lease
)

// hostVersion is the version of the host's protocol; the info reply names it, and a
// gateway refuses a host that names another.
const hostVersion = "1"

// hostMaxLine bounds a request or reply line; it is much smaller than the guest's
// wire.MaxLine, since no request carries data.
const hostMaxLine = 4 << 10

// hostRequest is a request line.
type hostRequest struct {
	Op      string `json:"op"`
	ID      string `json:"id,omitempty"`
	MemMiB  int    `json:"mem_mib,omitempty"`
	VCPU    int    `json:"vcpu,omitempty"`
	WorkMiB int    `json:"work_mib,omitempty"`
	Egress  bool   `json:"egress,omitempty"` // create: relay the guest's egress to the gateway
}

// hostReply is a reply line. Error is set when the request failed.
type hostReply struct {
	Error   string `json:"error,omitempty"`
	Reason  string `json:"reason,omitempty"` // with Error: sandbox.ReasonHostFull or ReasonDiskFull for a refusal over the host's caps
	ID      string `json:"id,omitempty"`
	Version string `json:"version,omitempty"`
}

// readLine reads one line of at most hostMaxLine bytes from r into v. It reads r a byte
// at a time, so nothing after the line is consumed: the bytes that follow a reply on an
// agent or egress connection belong to the stream.
func readLine(r io.Reader, v any) error {
	return wire.Read(bufio.NewReaderSize(io.LimitReader(oneByte{r}, hostMaxLine), 64), v)
}

// oneByte reads at most one byte per Read.
type oneByte struct{ r io.Reader }

func (o oneByte) Read(p []byte) (int, error) {
	if len(p) > 1 {
		p = p[:1]
	}
	return o.r.Read(p)
}

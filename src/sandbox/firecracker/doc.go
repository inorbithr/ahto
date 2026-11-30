// Package firecracker is the sandbox provider that runs each sandbox as a Firecracker
// microVM under the jailer (atlas/rfc/0028). It talks to the VMM through a small native
// client over the API socket, starts the VMM only inside a chroot with its own uid, gid,
// pid and mount namespaces and cgroup limits, gives the guest no network device, and
// reaches the guest agent over vsock. The guest's only way out is the host's vsock
// forwarder (src/vsock) to an egress gate (src/egress).
//
// The provider runs on Linux only; elsewhere New returns sandbox.ErrUnsupported.
package firecracker

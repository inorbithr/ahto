// Package vsock is the host end of a Firecracker microVM's vsock device. A guest with no
// network device reaches the host only through vsock, and Firecracker turns a guest
// connection to host port P into a connection to the Unix socket "<uds_path>_P". A
// Forwarder listens on those sockets for a fixed set of ports and splices each
// connection to one loopback TCP address, so the guest reaches the services named in the
// map and nothing else. Dial is the other direction: a host connection to a port the
// guest listens on.
//
// Firecracker runs on Linux only. The package builds on every Unix (tests run with plain
// Unix sockets, no VM); on other systems it holds no API.
package vsock

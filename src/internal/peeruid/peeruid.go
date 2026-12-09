// Package peeruid finds which user owns the other end of a connection on this machine.
// A loopback gateway cannot tell a call from the agent's program (another user, same
// network namespace) from one of its own CLI, except by this: the kernel lists every
// socket with its owner's uid, and the client end of a loopback connection is a socket
// whose local address is the server's view of the peer. Linux only; elsewhere Of says it
// does not know.
package peeruid

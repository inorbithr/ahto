//go:build linux

package peeruid

import (
	"bufio"
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

// Of is the uid of the socket whose own address is addr, the peer address of an accepted
// loopback connection ("127.0.0.1:54321"). ok is false when no such socket is listed, or
// addr is not an address.
func Of(addr string) (uid uint32, ok bool) {
	ap, err := netip.ParseAddrPort(addr)
	if err != nil {
		return 0, false
	}
	ip := ap.Addr().Unmap()
	port := fmt.Sprintf("%04X", ap.Port())
	if ip.Is4() {
		if u, found := scan("/proc/net/tcp", hexAddr(ip, false)+":"+port); found {
			return u, true
		}
	}
	// An IPv6 peer is in the second table, and so is an IPv4 peer of a dual-stack socket.
	if u, found := scan("/proc/net/tcp6", hexAddr(ip, true)+":"+port); found {
		return u, true
	}
	return 0, false
}

// hexAddr is ip as /proc/net/tcp writes it: each 32-bit word of the address in
// little-endian hex. v6 writes an IPv4 address in the IPv6 file's mapped form.
func hexAddr(ip netip.Addr, v6 bool) string {
	var b []byte
	switch {
	case ip.Is4() && !v6:
		a := ip.As4()
		b = a[:]
	case ip.Is4():
		a := ip.As4()
		b = append([]byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0xff, 0xff}, a[:]...)
	default:
		a := ip.As16()
		b = a[:]
	}
	var sb strings.Builder
	for i := 0; i < len(b); i += 4 {
		fmt.Fprintf(&sb, "%02X%02X%02X%02X", b[i+3], b[i+2], b[i+1], b[i])
	}
	return sb.String()
}

// scan reads one /proc/net table for the row whose local address is want, and returns the
// uid column.
func scan(path, want string) (uint32, bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	sc.Scan() // the header
	for sc.Scan() {
		fs := strings.Fields(sc.Text())
		if len(fs) > 7 && fs[1] == want {
			if u, err := strconv.ParseUint(fs[7], 10, 32); err == nil {
				return uint32(u), true
			}
		}
	}
	return 0, false
}

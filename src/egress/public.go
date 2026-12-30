package egress

import (
	"net"
	"net/netip"
	"slices"
)

// block is an address range a Gate never dials, with the reason it logs.
type block struct {
	prefix netip.Prefix
	reason string
}

// blocked lists the ranges of the IANA IPv4 and IPv6 Special-Purpose Address Registries,
// plus multicast and the IPv6 forms that carry an IPv4 address inside. A few registry
// entries that are globally reachable anycast services (192.0.0.9, 2001:1::1 and their
// like) fall inside a larger range listed here and are refused with it. RFC 0022 names
// the source of each range.
var blocked = func() []block {
	var bs []block
	for _, b := range [...]struct{ prefix, reason string }{
		{"0.0.0.0/8", "this network"},
		{"10.0.0.0/8", "private"},
		{"100.64.0.0/10", "shared address space"},
		{"127.0.0.0/8", "loopback"},
		{"168.63.129.16/32", "cloud host service"}, // a cloud's own services, on a public address
		{"169.254.0.0/16", "link-local"},
		{"172.16.0.0/12", "private"},
		{"192.0.0.0/24", "protocol assignments"},
		{"192.0.2.0/24", "documentation"},
		{"192.88.99.0/24", "6to4 relay"},
		{"192.168.0.0/16", "private"},
		{"198.18.0.0/15", "benchmarking"},
		{"198.51.100.0/24", "documentation"},
		{"203.0.113.0/24", "documentation"},
		{"224.0.0.0/4", "multicast"},
		{"240.0.0.0/4", "reserved"}, // holds 255.255.255.255, the limited broadcast
		{"::/128", "unspecified"},
		{"::1/128", "loopback"},
		{"64:ff9b::/96", "IPv4 translation"},
		{"64:ff9b:1::/48", "IPv4 translation"},
		{"100::/64", "discard"},
		{"100:0:0:1::/64", "dummy prefix"},
		{"2001::/23", "protocol assignments"}, // holds Teredo 2001::/32 and benchmarking 2001:2::/48
		{"2001:db8::/32", "documentation"},
		{"2002::/16", "6to4"},
		{"3fff::/20", "documentation"},
		{"5f00::/16", "segment routing"},
		{"fc00::/7", "unique-local"},
		{"fe80::/10", "link-local"},
		{"ff00::/8", "multicast"},
	} {
		bs = append(bs, block{netip.MustParsePrefix(b.prefix), b.reason})
	}
	return bs
}()

// globalV6 is the IPv6 global unicast space; any IPv6 address outside it is refused.
var globalV6 = netip.MustParsePrefix("2000::/3")

// refusal says why a must not be dialed, or "" when it is a public unicast address. An
// IPv4-mapped IPv6 address is judged by the IPv4 address inside it.
func refusal(a netip.Addr) string {
	if !a.IsValid() {
		return "invalid address"
	}
	if a.Zone() != "" {
		return "zoned address"
	}
	a = a.Unmap()
	for _, b := range blocked {
		if b.prefix.Contains(a) {
			return b.reason
		}
	}
	if a.Is6() && !globalV6.Contains(a) {
		return "outside global unicast"
	}
	return ""
}

// Special says which special-purpose range a is in, such as "documentation", "loopback" or
// "private", or "" for a public unicast address: the ranges a Gate refuses, which the
// public-safety check also reads (secscan.Public).
func Special(a netip.Addr) string { return refusal(a) }

// hostRefusal says why a must not be dialed as one of this host's own addresses, or ""
// when it is not one. When the host's addresses cannot be read, every address is refused.
func hostRefusal(a netip.Addr) string {
	own, err := hostAddrs()
	if err != nil {
		return "host addresses unknown"
	}
	if ownAddr(a, own) {
		return "host address"
	}
	return ""
}

// ownAddr reports whether a is one of hosts. IPv4-mapped forms and zones do not matter.
func ownAddr(a netip.Addr, hosts []netip.Addr) bool {
	a = a.Unmap().WithZone("")
	for _, h := range hosts {
		if h.Unmap().WithZone("") == a {
			return true
		}
	}
	return false
}

// HostNetwork reports whether a is an address of this host or in the network of one of its
// interfaces, a public one too: a place this host may reach when others cannot. It is true when
// the interfaces cannot be read.
func HostNetwork(a netip.Addr) bool {
	nets, err := hostNets()
	if err != nil {
		return true
	}
	a = a.Unmap().WithZone("")
	return slices.ContainsFunc(nets, func(p netip.Prefix) bool { return p.Contains(a) || p.Addr() == a })
}

// hostNets lists the networks of this host's interfaces, each with the host's address in it.
// Tests replace it.
var hostNets = func() ([]netip.Prefix, error) {
	as, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	out := make([]netip.Prefix, 0, len(as))
	for _, a := range as {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			out = append(out, p)
		} else if ip, err := netip.ParseAddr(a.String()); err == nil {
			out = append(out, netip.PrefixFrom(ip, ip.BitLen()))
		}
	}
	return out, nil
}

// hostAddrs lists the addresses of this host's own interfaces, public ones too, read at
// each check so an address added later is refused as well. A guest behind the gate must
// not reach a service the host serves on its own public address. Tests replace it.
var hostAddrs = func() ([]netip.Addr, error) {
	nets, err := hostNets()
	out := make([]netip.Addr, len(nets))
	for i, p := range nets {
		out[i] = p.Addr()
	}
	return out, err
}

// Package p2p is ahto's peer-to-peer node: a key per node, a closed network per
// organization, several bootstrap peers, and a node that knows its own addresses
// (atlas/rfc/0008). Nobody joins a network unless the node's peer list, or the
// organization's signed membership log, lets them in.
package p2p

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
	"go.yaml.in/yaml/v4"

	"github.com/inorbithr/ahto/src/internal/datadir"
	"github.com/inorbithr/ahto/src/internal/repoglob"
)

// Node modes.
const (
	ModeServer = "server" // listens, answers others, may relay
	ModeClient = "client" // dials out only
)

// Admission modes of a network.
const (
	// AdmitList lets in only the peers enabled in the node's peer list and its pinned
	// bootstrap peers.
	AdmitList = "list"
	// AdmitMembers lets in the live members of the organization's membership log, which
	// the network's CA signs (members.go), and its pinned bootstrap peers; the peer list
	// then only names where to dial and who is disabled.
	AdmitMembers = "members"
)

// DefaultPort is the port P2P listens on, UDP for QUIC and TCP.
const DefaultPort = 4100

// Settings are the p2p section of the config.
type Settings struct {
	// Enabled starts the node with `ahto serve`. Off by default; AHTO_P2P_ENABLED.
	Enabled bool `yaml:"enabled"`
	// Mode is server (listens and answers) or client (dials out only). Default server.
	Mode string `yaml:"mode"`
	// Dir holds the node keys, the membership logs and the psk files. Default $XDG_DATA_HOME/ahto/p2p, else
	// $HOME/.local/share/ahto/p2p.
	Dir string `yaml:"dir"`
	// Listen are the multiaddresses a server listens on, for a network that sets none of its
	// own. Default QUIC and TCP on 0.0.0.0 port 4100.
	Listen []string `yaml:"listen"`
	// Announce are addresses to advertise in place of the ones the node finds itself, for a
	// network that sets none of its own. Only with one network: the addresses would link them.
	Announce []string `yaml:"announce"`
	// NAT says how the node gets through NAT.
	NAT NAT `yaml:"nat"`
	// Phone is the phone link (RFC 0052).
	Phone Phone `yaml:"phone"`
	// DHT runs the network's private Kademlia DHT, so members find each other's addresses
	// from the bootstrap peers alone. Default on.
	DHT *bool `yaml:"dht"`
	// Limits bound the connections the node keeps.
	Limits Limits `yaml:"limits"`
	// Networks are the closed networks the node is in (RFC 0034: an organization is one). Each
	// runs its own host with its own key, so two organizations see unrelated peer IDs.
	Networks []Network `yaml:"networks"`
}

// Phone is the phone link: items to the paired phone and its signed answers back (RFC 0052).
type Phone struct {
	// Enabled serves PhoneLinkService on the gateway, for the terminal app on this machine.
	// Default off.
	Enabled bool `yaml:"enabled"`
	// Agents lets the terminal app publish its agents table and a status value to the paired
	// phones (PublishAgents, PublishStatus). They are names and projects, so it is its own
	// switch beside Enabled. Default off.
	Agents bool `yaml:"agents"`
	// Push sends a generic APNs alert to a paired phone that is away when an item is published
	// (RFC 0052, step 10). Off by default.
	Push PushSettings `yaml:"push"`
	// Terminals lets the terminal app share tabs read-only with the paired phones
	// (PublishShares, PushTerminalFrame). Terminal output is the person's data, so it is its
	// own switch. Default off.
	Terminals bool `yaml:"terminals"`
	// Attest is the App Attest mode: off (no challenge, nothing checked), warn (checked, a failure is
	// logged and counted, the answer goes on) or require (an answer without a valid assertion is
	// refused). Empty means warn. It takes effect only with AttestAppID set.
	Attest string `yaml:"attest"`
	// AttestAppID is the app App Attest must name: "<team id>.<bundle id>". Empty leaves App Attest off.
	AttestAppID string `yaml:"attest_app_id"`
	// Requests lets a paired phone's signed request to start work (a workflow, a new agent tab, a
	// line of text) reach the terminal app, which verifies and decides (RFC 0052, "The phone may start
	// work on the Mac"). It is the gateway's second lock: the app has its own switch. Default off.
	Requests bool `yaml:"requests"`
	// Views lets the terminal app offer discussions and tasks to the paired phones it names
	// (PublishViews, PushViewPart; RFC 0074). Default on, unlike the other switches: by itself it
	// sends nothing, and the app's list of phones is the switch a person uses. False forbids it.
	Views *bool `yaml:"views"`
}

// ViewsOn is whether views may be served: yes, when the setting says nothing.
func (p Phone) ViewsOn() bool { return p.Views == nil || *p.Views }

// AttestMode is the effective App Attest mode: the setting, warn when empty.
func (p Phone) AttestMode() string {
	if p.Attest == "" {
		return AttestWarn
	}
	return p.Attest
}

// Capabilities names the phone link switches that are on, for GetInfo: "p2p.phone" when
// the link is served, with "p2p.phone.agents", "p2p.phone.terminals" and "p2p.phone.views" for
// its sub-switches, "p2p.phone.may_type" with the terminals, and "p2p.phone.own_phones": PublishItems
// takes own_phones. Nothing while p2p itself or the link is off: a sub-switch may stay on then and
// does nothing.
func (s Settings) Capabilities() []string {
	if !s.Enabled || !s.Phone.Enabled {
		return nil
	}
	out := []string{"p2p.phone", "p2p.phone.own_phones"}
	if s.Phone.Agents {
		out = append(out, "p2p.phone.agents")
	}
	if s.Phone.Terminals {
		// may_type: PublishShares takes PhoneTerminal.may_type, which an older gateway refuses.
		out = append(out, "p2p.phone.terminals", "p2p.phone.may_type")
	}
	if s.Phone.ViewsOn() {
		out = append(out, "p2p.phone.views")
	}
	return out
}

// NAT says how a node gets through NAT.
type NAT struct {
	// PortMap asks the router for a port with UPnP or NAT-PMP. Default on.
	PortMap *bool `yaml:"port_map"`
	// AutoNAT asks peers whether each address is reachable (AutoNAT v2). Default on.
	AutoNAT *bool `yaml:"autonat"`
	// HolePunching connects two nodes behind NAT directly. Default on.
	HolePunching *bool `yaml:"hole_punching"`
	// RelayService relays for other members. true starts the hop once AutoNAT says the node
	// is public; always starts it at once (a firewalled VM AutoNAT cannot confirm). Set it
	// on bootstrap nodes. Default off.
	RelayService RelayService `yaml:"relay_service"`
	// RelayClient uses the network's own relays (live members with the relay role). A server
	// that is not publicly reachable keeps a reservation on them, so members can dial it
	// through a circuit; a client (a phone) holds none but may dial through one. Both may
	// carry the membership sync over a relayed connection. Needs autonat. Default off.
	RelayClient bool `yaml:"relay_client"`
	// RelayLimits sizes the hop for member sessions. Default off.
	RelayLimits RelayLimits `yaml:"relay_limits"`
	// Reachability decides whether the node waits for AutoNAT to say if it is public:
	// auto (default) does; private says it is behind NAT at once, so a relay client reserves
	// on a relay without waiting for AutoNAT; public says it is reachable, so no reservation.
	Reachability Reachability `yaml:"reachability"`
}

// Reachability is what a node assumes about being dialed from outside.
type Reachability uint8

// The reachability modes.
const (
	ReachAuto    Reachability = iota // AutoNAT decides (go-libp2p's default)
	ReachPrivate                     // behind NAT, whatever AutoNAT says
	ReachPublic                      // dialable, whatever AutoNAT says
)

var reachNames = [...]string{"auto", "private", "public"}

// UnmarshalYAML reads auto, private or public.
func (r *Reachability) UnmarshalYAML(n *yaml.Node) error {
	var v string
	if err := n.Decode(&v); err != nil {
		return err
	}
	if v == "" {
		v = "auto"
	}
	i := slices.Index(reachNames[:], v)
	if i < 0 {
		return fmt.Errorf("p2p.nat.reachability: %q is not auto, private or public", v)
	}
	*r = Reachability(i)
	return nil
}

// MarshalYAML writes what UnmarshalYAML reads.
func (r Reachability) MarshalYAML() (any, error) {
	return reachNames[min(r, ReachPublic)], nil
}

// option is the libp2p option for the mode; auto adds none.
func (r Reachability) option() []libp2p.Option {
	switch r {
	case ReachPrivate:
		return []libp2p.Option{libp2p.ForceReachabilityPrivate()}
	case ReachPublic:
		return []libp2p.Option{libp2p.ForceReachabilityPublic()}
	}
	return nil
}

// RelayService says when a node starts the circuit v2 relay hop.
type RelayService uint8

// The relay hop modes.
const (
	RelayOff    RelayService = iota // never
	RelayOn                         // when AutoNAT reports the node public (go-libp2p's rule)
	RelayAlways                     // at start, whatever AutoNAT says
)

// UnmarshalYAML reads false, true or always.
func (r *RelayService) UnmarshalYAML(n *yaml.Node) error {
	var v string
	if err := n.Decode(&v); err != nil {
		return err
	}
	switch v {
	case "false", "":
		*r = RelayOff
	case "true":
		*r = RelayOn
	case "always":
		*r = RelayAlways
	default:
		return fmt.Errorf("p2p.nat.relay_service: %q is not false, true or always", v)
	}
	return nil
}

// MarshalYAML writes what UnmarshalYAML reads.
func (r RelayService) MarshalYAML() (any, error) {
	return [...]string{"false", "true", "always"}[min(r, RelayAlways)], nil
}

// RelayLimits sizes a relay for member sessions (RFC 0051 section 3). With member_session
// off nothing here applies: the hop keeps go-libp2p's defaults and lets any connected
// member reserve and connect. With it on, only live members may reserve (and not a client)
// or open a circuit, the zero fields below take the member-session values, and a relayed
// connection may carry the membership sync (network.WithAllowLimitedConn).
type RelayLimits struct {
	MemberSession bool `yaml:"member_session"`
	// Reservations is the most reservations held at once. Default 32.
	Reservations int `yaml:"reservations"`
	// ReservationTTL is how long a reservation lasts before it is renewed. Default 1h.
	ReservationTTL time.Duration `yaml:"reservation_ttl"`
	// CircuitsPerPeer is the most circuits a peer holds, as source or destination. Default 4.
	CircuitsPerPeer int `yaml:"circuits_per_peer"`
	// Duration is how long a circuit lives. Default 10m.
	Duration time.Duration `yaml:"duration"`
	// Bytes is how much one circuit carries each way. Default 64 MiB.
	Bytes int64 `yaml:"bytes"`
	// BufferSize is the copy buffer of each circuit direction. Default 2048.
	BufferSize int `yaml:"buffer_size"`
}

// Limits bound the connections a node keeps.
type Limits struct {
	// MaxPeers is how many peers the node keeps connected before it trims. Default 200.
	MaxPeers int `yaml:"max_peers"`
	// MaxConnsPerIP is the most connections from one IP address. Default 8.
	MaxConnsPerIP int `yaml:"max_conns_per_ip"`
	// MaxConnRate is the most new connections per second from one IP address, with a burst
	// of twice that. The gater counts them before the security handshake (TCP). IPv6 is
	// counted per /64 (one host holds a whole /64); IPv4 per address. Default 0: off,
	// no limit. A positive value turns the limiter on.
	MaxConnRate int `yaml:"max_conn_rate"`
	// MemberLaneSources is how many source addresses of members the node keeps in the member
	// lane, a share of the inbound slots strangers cannot fill (see memberLane). Default 1024;
	// -1 turns the lane off.
	MemberLaneSources int `yaml:"member_lane_sources"`
}

// Network is one closed network the node is in.
type Network struct {
	// ID names the network; its protocols start with /ahto/<id>.
	ID string `yaml:"id"`
	// CA is the organization's CA public key, "ed25519:<base64>". Empty for a network
	// that admits from the peer list only.
	CA string `yaml:"ca"`
	// Fingerprint is the hash of the network's genesis entry, as the admin sent it apart
	// from the invite. `ahto p2p join` saves it; when set, every load of the membership
	// log refuses a genesis that does not hash to it, even one the CA signed. Optional:
	// a network joined or written by hand before it existed has none.
	Fingerprint string `yaml:"fingerprint"`
	// Admission is list or members. Default list when CA is empty, members otherwise.
	Admission string `yaml:"admission"`
	// KeyFile is this node's key for the network, in Dir unless absolute. Default
	// <id>.key. `ahto p2p init` makes it.
	KeyFile string `yaml:"key_file"`
	// PSKFile is a pre-shared key, in Dir unless absolute: only nodes that hold it can
	// even start a handshake. It works over TCP only, so a network with it cannot listen
	// on or dial QUIC. `ahto p2p psk` makes it. Optional.
	PSKFile string `yaml:"psk_file"`
	// Bootstrap are the peers dialed first, each a multiaddress ending in /p2p/<peer id>.
	// They may connect unless the peer list disables them.
	Bootstrap []string `yaml:"bootstrap"`
	// Peers is this node's own list of who may connect, on a list network; on a members
	// network the log decides and a peer here is only disabled or named. Reloaded on SIGHUP.
	Peers []Peer `yaml:"peers"`
	// Authority is this node's part in the network's authority group (RFC 0014).
	Authority Authority `yaml:"authority"`
	// Audit is where this node copies its audit events for a SIEM shipper, and how long
	// their files are kept (RFC 0014).
	Audit Audit `yaml:"audit"`
	// Listen are this network's own listen addresses; p2p.listen when empty. Each network
	// sets its own when there is more than one, and no address is in two.
	Listen []string `yaml:"listen"`
	// Announce are this network's own announced addresses; p2p.announce when empty.
	Announce []string `yaml:"announce"`
	// Share is what this node gives the network: repository globs with read or run access
	// (RFC 0034). Empty, the default, shares nothing. Reloaded on SIGHUP.
	Share []Share `yaml:"share"`
}

// Audit is a node's copy of its network's audit events, and their retention (RFC 0014).
type Audit struct {
	// Dir gets one <day>.jsonl a UTC day, the network's events and this node's, oldest
	// first, one JSON object a line, in p2p.dir unless absolute. Default "": no copy.
	Dir string `yaml:"dir"`
	// Retention is how long the copy's day files and the node's own journal files are
	// kept. The log itself is never trimmed. Default 8760h, at least 24h.
	Retention time.Duration `yaml:"retention"`
}

// defaultRetention is how long audit files are kept when audit.retention is unset.
const defaultRetention = 365 * 24 * time.Hour

// Authority is a node's part in its network's authority group (RFC 0014).
type Authority struct {
	// Member makes this node a voter of the group that commits the v2 membership log, and
	// turns sign-in on for its gateway. Default false: identity off.
	Member bool `yaml:"member"`
	// Voters are the peer IDs of the group's first voters, the same list on each of them.
	// Read once, when the group starts on an empty folder. Default this node alone.
	Voters []string `yaml:"voters"`
	// Dir holds the group's Raft log, stable store and snapshots, and the node's
	// sessions, in p2p.dir unless absolute. Default <id>.authority.
	Dir string `yaml:"dir"`
	// CheckpointEvery runs this node as the CA holder: it loads the network's CA key (the file
	// `ahto p2p ca init` made, in p2p.dir) and, while it leads the group, appends a CA-signed
	// checkpoint entry once every this many entries since the last. Zero, the default, never does; the CA key then
	// stays offline. `ahto p2p ca checkpoint` appends one on demand on such a node.
	CheckpointEvery uint64 `yaml:"checkpoint_every"`
}

// Peer is one entry of a node's peer list.
type Peer struct {
	// ID is the peer ID, 12D3KooW...
	ID string `yaml:"id"`
	// Name is a label for logs and status.
	Name string `yaml:"name"`
	// Enabled lets the peer connect. False refuses it and closes its connections, even
	// when it is a bootstrap peer or a member. Default true.
	Enabled *bool `yaml:"enabled"`
}

// On reports whether the entry lets the peer connect.
func (p Peer) On() bool { return p.Enabled == nil || *p.Enabled }

// SetDefaults fills what is not set. config.Load runs it before the config files are
// read, so a network that comes from a file is defaulted by Admit and KeyPath instead.
func (s *Settings) SetDefaults() {
	if s.Mode == "" {
		s.Mode = ModeServer
	}
	if s.Dir == "" {
		s.Dir = DefaultDir()
	}
	if len(s.Listen) == 0 && s.Mode == ModeServer {
		s.Listen = []string{fmt.Sprintf("/ip4/0.0.0.0/tcp/%d", DefaultPort)}
		// A psk works over TCP only, so a network with one listens on TCP alone.
		if !slices.ContainsFunc(s.Networks, func(n Network) bool { return n.PSKFile != "" }) {
			s.Listen = append([]string{fmt.Sprintf("/ip4/0.0.0.0/udp/%d/quic-v1", DefaultPort)}, s.Listen...)
		}
	}
	on := func(b **bool) {
		if *b == nil {
			t := true
			*b = &t
		}
	}
	on(&s.DHT)
	on(&s.Phone.Views)
	on(&s.NAT.PortMap)
	on(&s.NAT.AutoNAT)
	on(&s.NAT.HolePunching)
	if s.Limits.MaxPeers == 0 {
		s.Limits.MaxPeers = 200
	}
	if s.Limits.MaxConnsPerIP == 0 {
		s.Limits.MaxConnsPerIP = 8
	}
	if s.Limits.MemberLaneSources == 0 {
		s.Limits.MemberLaneSources = defaultLaneSources
	}
	for i := range s.Networks {
		n := &s.Networks[i]
		n.Admission = n.Admit()
		if n.KeyFile == "" && n.ID != "" {
			n.KeyFile = n.ID + ".key"
		}
	}
}

// TCPOnly is addrs without the QUIC ones: a psk works over TCP only.
func TCPOnly(addrs []string) []string {
	var out []string
	for _, a := range addrs {
		if m, err := ma.NewMultiaddr(a); err == nil && !isQUIC(m) {
			out = append(out, a)
		}
	}
	return out
}

// probeTCP asks the OS for a free TCP port by binding port 0 (a variable so a test can offer chosen ports).
var probeTCP = func(ctx context.Context) (net.Listener, error) {
	var lc net.ListenConfig
	return lc.Listen(ctx, "tcp", "0.0.0.0:0") //nolint:gosec // the node listens on all interfaces, so the probe binds the same way
}

// FreeListen picks listen addresses for one more network on this node: a TCP port, and the
// same UDP port for QUIC unless tcpOnly, that the OS has free now and no network of s listens
// on (a fixed port), so a new network never collides with the others (issue #1583).
func (s Settings) FreeListen(tcpOnly bool) ([]string, error) {
	used := map[string]bool{}
	all := slices.Clone(s.Listen)
	for _, n := range s.Networks {
		all = append(all, n.Listen...)
	}
	for _, a := range all {
		if m, err := ma.NewMultiaddr(a); err == nil {
			for _, p := range []int{ma.P_TCP, ma.P_UDP} {
				if v, err := m.ValueForProtocol(p); err == nil {
					used[v] = true
				}
			}
		}
	}
	var lc net.ListenConfig
	ctx := context.Background()
	var tried []string
	for range 32 {
		l, err := probeTCP(ctx)
		if err != nil {
			return nil, fmt.Errorf("p2p: no free port to listen on: %w", err)
		}
		port := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
		_ = l.Close()
		tried = append(tried, port)
		if used[port] {
			continue
		}
		out := []string{"/ip4/0.0.0.0/tcp/" + port}
		if !tcpOnly {
			u, err := lc.ListenPacket(ctx, "udp", "0.0.0.0:"+port) //nolint:gosec // as above
			if err != nil {
				continue
			}
			_ = u.Close()
			out = append([]string{"/ip4/0.0.0.0/udp/" + port + "/quic-v1"}, out...)
		}
		return out, nil
	}
	return nil, fmt.Errorf("p2p: no free port to listen on (tried %s; each was in use by another network or for UDP)", strings.Join(tried, ", "))
}

// ListenFor is what network n listens on: its own listen, else p2p.listen.
func (s Settings) ListenFor(n Network) []string {
	if len(n.Listen) > 0 {
		return n.Listen
	}
	return s.Listen
}

// AnnounceFor is what network n announces: its own announce, else p2p.announce.
func (s Settings) AnnounceFor(n Network) []string {
	if len(n.Announce) > 0 {
		return n.Announce
	}
	return s.Announce
}

// DefaultDir is where node keys are kept when p2p.dir is not set.
func DefaultDir() string { return datadir.Join("p2p") }

// Admit is the network's admission mode: as set, else list without a CA and members
// with one.
func (n Network) Admit() string {
	switch {
	case n.Admission != "":
		return n.Admission
	case n.CA != "":
		return AdmitMembers
	}
	return AdmitList
}

// KeyPath is the network's key file: key_file, else <id>.key, in Dir unless absolute.
func (s Settings) KeyPath(n Network) string {
	f := n.KeyFile
	if f == "" {
		f = n.ID + ".key"
	}
	return s.file(f)
}

// AuthorityDir is the network's authority.dir, else <id>.authority, in Dir unless absolute.
func (s Settings) AuthorityDir(n Network) string {
	f := n.Authority.Dir
	if f == "" {
		f = n.ID + ".authority"
	}
	return s.file(f)
}

// LocalAgentsPath is the file of this node's own agent credentials (identity.LocalAgents),
// in AuthorityDir. It is a file of this node, not an entry of the membership log.
func (s Settings) LocalAgentsPath(n Network) string {
	return filepath.Join(s.AuthorityDir(n), "local-agents")
}

// GenesisPath is the founding log `ahto p2p ca init` writes for an authority member, the
// entries its group starts with (RFC 0014): genesis in AuthorityDir.
func (s Settings) GenesisPath(n Network) string {
	return filepath.Join(s.AuthorityDir(n), "genesis")
}

// PSKPath is the network's psk_file in Dir unless absolute, or "" when it has none.
func (s Settings) PSKPath(n Network) string {
	if n.PSKFile == "" {
		return ""
	}
	return s.file(n.PSKFile)
}

// AuditDir is the network's audit.dir in Dir unless absolute, or "" when it has none.
func (s Settings) AuditDir(n Network) string {
	if n.Audit.Dir == "" {
		return ""
	}
	return s.file(n.Audit.Dir)
}

// AuditRetention is the network's audit.retention, else a year.
func (n Network) AuditRetention() time.Duration {
	if n.Audit.Retention == 0 {
		return defaultRetention
	}
	return n.Audit.Retention
}

// file is f in Dir, or f itself when it is absolute.
func (s Settings) file(f string) string {
	if filepath.IsAbs(f) {
		return f
	}
	return filepath.Join(s.Dir, f)
}

// NetworkFile is a file a network keeps: its kind (key, log, psk, ca, revoked, seen, addrs) and its
// cleaned absolute path.
type NetworkFile struct{ Kind, Path string }

// Files is the files network n keeps, by the names the settings give: the key, the log, the
// pre-shared key (when it has one), the CA key, the revoked invite ids, the last-seen
// times and the last-known addresses. Leaving a network deletes only these, and keeps one another network names too
// (LeaveNetwork, SharedFiles).
func (s Settings) Files(n Network) []NetworkFile {
	var out []NetworkFile
	for _, f := range []NetworkFile{
		{"key", s.KeyPath(n)}, {"log", s.LogPath(n)}, {"psk", s.PSKPath(n)},
		{"ca", s.CAKeyPath(n)}, {"revoked", s.RevokedPath(n)}, {"seen", s.SeenPath(n)},
		{"addrs", s.AddrsPath(n)},
	} {
		if f.Path == "" {
			continue
		}
		if abs, err := filepath.Abs(f.Path); err == nil {
			f.Path = abs
		}
		out = append(out, NetworkFile{f.Kind, filepath.Clean(f.Path)})
	}
	return out
}

// SharedFiles lists the files that two networks name, one text each ("networks[1].psk_file:
// <path> is also the psk file of networks[0]"). It is a warning, not a Validate error: a
// gateway that shared a psk_file or key_file before must keep starting. Leaving one of the
// networks keeps the shared file.
func (s Settings) SharedFiles() []string {
	var out []string
	owners := map[string]int{}
	for i, n := range s.Networks {
		for _, kp := range s.Files(n) {
			if o, ok := owners[kp.Path]; !ok {
				owners[kp.Path] = i
			} else if o != i {
				field := "key_file"
				if kp.Kind == "psk" {
					field = "psk_file"
				}
				out = append(out, fmt.Sprintf("networks[%d].%s: %s is also the %s file of networks[%d]", i, field, kp.Path, kp.Kind, o))
			}
		}
	}
	return out
}

// Network is the network named id, or the only one when id is empty.
func (s Settings) Network(id string) (Network, error) {
	if id == "" && len(s.Networks) == 1 {
		return s.Networks[0], nil
	}
	for _, n := range s.Networks {
		if n.ID == id {
			return n, nil
		}
	}
	if id == "" {
		return Network{}, fmt.Errorf("p2p: %d networks in p2p.networks; name one with --network", len(s.Networks))
	}
	return Network{}, fmt.Errorf("p2p: no network %q in p2p.networks", id)
}

// Validate reports every problem, each naming its field. Settings with Enabled off are
// still checked, so a mistake shows before the day P2P is turned on.
func (s Settings) Validate() error {
	var errs []error
	bad := func(field, format string, a ...any) {
		errs = append(errs, fmt.Errorf("p2p.%s: "+format, append([]any{field}, a...)...))
	}
	if s.Mode != ModeServer && s.Mode != ModeClient {
		bad("mode", "%q is not server or client", s.Mode)
	}
	if s.Mode == ModeClient && s.NAT.RelayService != RelayOff {
		bad("nat.relay_service", "a client does not relay; set mode: server")
	}
	if s.NAT.RelayService == RelayAlways && !s.NAT.RelayLimits.MemberSession {
		bad("nat.relay_service", "always needs nat.relay_limits.member_session: true; without it any pinned peer may reserve")
	}
	if s.NAT.RelayService == RelayOn && s.NAT.Reachability == ReachPublic && !s.NAT.RelayLimits.MemberSession {
		bad("nat.reachability", "public with relay_service: true starts the hop at once and needs nat.relay_limits.member_session: true; without it any pinned peer may reserve")
	}
	if s.NAT.RelayClient && s.NAT.AutoNAT != nil && !*s.NAT.AutoNAT {
		bad("nat.relay_client", "needs nat.autonat: true")
	}
	if l := s.NAT.RelayLimits; !l.MemberSession {
		if l != (RelayLimits{}) {
			bad("nat.relay_limits", "set only with member_session: true")
		}
	} else if min(l.Reservations, l.CircuitsPerPeer, l.BufferSize) < 0 || min(l.ReservationTTL, l.Duration) < 0 || l.Bytes < 0 {
		bad("nat.relay_limits", "no value is negative")
	} else if s.NAT.RelayService == RelayOff {
		bad("nat.relay_limits", "member_session sizes the relay hop; set nat.relay_service")
	}
	// The other phone settings may stay on while the link, or networking, is off: they do nothing
	// then, and hold again when it goes on.
	switch s.Phone.Attest {
	case "", AttestOff, AttestWarn, AttestRequire:
	default:
		bad("phone.attest", "is off, warn or require")
	}
	if s.Phone.Enabled {
		if err := attestRootsError(s.Phone.AttestAppID, s.Phone.AttestMode(), appleAppAttestRootPEM); err != nil {
			bad("phone.attest_app_id", "%s", err)
		}
	}
	if s.Enabled && s.Dir == "" {
		bad("dir", "not set and no home directory to default to")
	}
	quic := false
	for i, a := range s.Listen {
		m, err := ma.NewMultiaddr(a)
		if err != nil {
			bad(fmt.Sprintf("listen[%d]", i), "%v", err)
			continue
		}
		quic = quic || isQUIC(m)
	}
	for i, a := range s.Announce {
		if _, err := ma.NewMultiaddr(a); err != nil {
			bad(fmt.Sprintf("announce[%d]", i), "%v", err)
		}
	}
	if s.Limits.MaxPeers < 1 || s.Limits.MaxConnsPerIP < 1 {
		bad("limits", "max_peers and max_conns_per_ip must be at least 1")
	}
	if s.Limits.MaxConnRate < 0 {
		bad("limits.max_conn_rate", "must be 0 (off) or at least 1 new connection per second per IP")
	}
	if s.Limits.MemberLaneSources < -1 {
		bad("limits.member_lane_sources", "must be -1 (off) or the number of member source addresses to keep")
	}
	if len(s.Networks) > 1 && len(s.Announce) > 0 {
		bad("announce", "with more than one network, each network sets its own announce")
	}
	if s.Enabled && len(s.Networks) == 0 {
		bad("networks", "p2p is enabled with no network")
	}
	seen := map[string]bool{}
	addrs := map[string]string{}
	members, shared := 0, 0
	for i, n := range s.Networks {
		f := fmt.Sprintf("networks[%d]", i)
		nquic := quic
		if len(n.Listen) > 0 {
			nquic = false
		}
		// claim records that network f binds a (field names it in an error); port 0 picks a
		// free port each time, so it never collides.
		claim := func(field, a string, m ma.Multiaddr) {
			if p, _ := m.ValueForProtocol(ma.P_TCP); p == "0" {
				return
			}
			if p, _ := m.ValueForProtocol(ma.P_UDP); p == "0" {
				return
			}
			if other, ok := addrs[m.String()]; ok {
				bad(field, "%s is also %s's", a, other)
			}
			addrs[m.String()] = f
		}
		for j, a := range n.Listen {
			m, err := ma.NewMultiaddr(a)
			if err != nil {
				bad(fmt.Sprintf("%s.listen[%d]", f, j), "%v", err)
				continue
			}
			nquic = nquic || isQUIC(m)
			claim(fmt.Sprintf("%s.listen[%d]", f, j), a, m)
		}
		// One network may listen on p2p.listen, and its ports are then its own; the others set
		// their own listen (a second would bind the same ports).
		if s.Mode == ModeServer && len(n.Listen) == 0 {
			if shared++; shared == 2 {
				bad(f+".listen", "with more than one network, each network sets its own listen")
			} else {
				for _, a := range s.Listen {
					if m, err := ma.NewMultiaddr(a); err == nil {
						claim(f+".listen", a, m)
					}
				}
			}
		}
		for j, a := range n.Announce {
			if _, err := ma.NewMultiaddr(a); err != nil {
				bad(fmt.Sprintf("%s.announce[%d]", f, j), "%v", err)
			}
		}
		if n.Authority.Member {
			if members++; members == 2 {
				bad(f+".authority.member", "only one network may set it; the identity service follows one authority")
			}
		}
		for j, sh := range n.Share {
			if !repoglob.Valid(sh.Repo) {
				bad(fmt.Sprintf("%s.share[%d].repo", f, j), "%q is not a repository glob such as github.com/acme/*", sh.Repo)
			}
			if parseAccess(sh.Access) == AccessNone {
				bad(fmt.Sprintf("%s.share[%d].access", f, j), "%q is not read or run", sh.Access)
			}
		}
		if !validID(n.ID) {
			bad(f+".id", "%q: use lower-case letters, digits and dashes", n.ID)
		} else if seen[n.ID] {
			bad(f+".id", "%q is listed twice", n.ID)
		}
		seen[n.ID] = true
		switch n.Admit() {
		case AdmitList:
		case AdmitMembers:
			if n.CA == "" {
				bad(f+".ca", "admission members needs the network's CA key; `ahto p2p ca init` prints it")
			}
		default:
			bad(f+".admission", "%q is not list or members", n.Admission)
		}
		if n.CA != "" {
			if _, err := ParseCA(n.CA); err != nil {
				bad(f+".ca", "%v", err)
			}
		}
		for j, b := range n.Bootstrap {
			check := func(string) error { _, err := peer.AddrInfoFromString(b); return err }
			if n.PSKFile != "" {
				check = CheckTCPBootstrap
			}
			if err := check(b); err != nil {
				bad(fmt.Sprintf("%s.bootstrap[%d]", f, j), "%v", err)
			}
		}
		if n.PSKFile != "" && s.NAT.RelayClient {
			bad("nat.relay_client", "network %s has a psk_file: a keyed network is TCP only and meant for sites, not phones; drop the psk_file (the log decides who is a member) or turn relay_client off", n.ID)
		}
		if n.PSKFile != "" && nquic {
			bad(f+".psk_file", "a psk works over TCP only; remove the quic listen addresses")
		}
		ids := map[peer.ID]bool{}
		for j, p := range n.Peers {
			id, err := peer.Decode(p.ID)
			if err != nil {
				bad(fmt.Sprintf("%s.peers[%d].id", f, j), "%q is not a peer ID", p.ID)
				continue
			}
			if ids[id] {
				bad(fmt.Sprintf("%s.peers[%d].id", f, j), "%s is listed twice", p.ID)
			}
			ids[id] = true
		}
		for j, v := range n.Authority.Voters {
			if _, err := peer.Decode(v); err != nil {
				bad(fmt.Sprintf("%s.authority.voters[%d]", f, j), "%q is not a peer ID", v)
			}
		}
		if r := n.Audit.Retention; r != 0 && r < 24*time.Hour {
			bad(f+".audit.retention", "%s is under 24h", r)
		}
	}
	return errors.Join(errs...)
}

var errPSKQUIC = errors.New("psk_file works over TCP only; give a tcp address")

// CheckTCPBootstrap says whether b, a bootstrap multiaddr ending in /p2p/<id>, can serve a
// network with a psk: it is refused when it reads wrong or has a quic address.
func CheckTCPBootstrap(b string) error {
	ai, err := peer.AddrInfoFromString(b)
	if err != nil {
		return fmt.Errorf("%q needs a /p2p/<peer id> part: %w", b, err)
	}
	if slices.ContainsFunc(ai.Addrs, isQUIC) {
		return fmt.Errorf("%q: %w", b, errPSKQUIC)
	}
	return nil
}

func isQUIC(m ma.Multiaddr) bool {
	_, err := m.ValueForProtocol(ma.P_QUIC_V1)
	return err == nil
}

func validID(id string) bool {
	if id == "" || len(id) > 63 || strings.HasPrefix(id, "-") {
		return false
	}
	return !slices.ContainsFunc([]byte(id), func(c byte) bool {
		return (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-'
	})
}

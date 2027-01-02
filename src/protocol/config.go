// Package protocol is the gateway: it puts every rpc of every registered gRPC backend
// behind MCP (streamable HTTP at /mcp, HTTP with server-sent events at /sse, and stdio
// through Gateway.ServeMCP), REST (the google.api.http routes, with server-sent events
// for streams), JSON-RPC 2.0 (at /rpc), WebSocket (at /ws), GraphQL (at /graphql), MQTT
// over WebSocket (at /mqtt) and gRPC itself, and describes the REST routes at
// /openapi.json. It is driven by protobuf descriptors, so a backend
// needs no code here.
//
// Every rpc has one entry in the catalog (Gateway.Rpcs, Gateway.Lookup) and one call
// path (Gateway.Call). A Surface is a way to reach the catalog over HTTP; a program
// that imports this package adds its own with Options.Surfaces, and serves its own
// gRPC services from inside the process with Options.Local.
//
// There is no authentication of its own. The gateway is meant to run on the machine of the
// person using it, listens on loopback unless told otherwise, and forwards calls as they
// come, unless Identity.Authorize asks each caller for a session (RFC 0014).
package protocol

import (
	"cmp"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/inorbithr/ahto/src/internal/loopback"
	"github.com/inorbithr/ahto/src/internal/repoglob"
)

// BaseBackend is the name of the backend served from inside the process.
const BaseBackend = "base"

// Defaults of Settings.
const (
	DefaultListen         = "127.0.0.1:8080"
	DefaultTimeout        = 30 * time.Second
	DefaultMaxStreamItems = 100
	DefaultStreamTimeout  = 10 * time.Second
)

// Values of Service.Descriptors besides a file path.
const (
	DescriptorsReflection = "reflection"
	DescriptorsEmbedded   = "embedded"
)

// AdminOff turns protocol.admin_listen off.
const AdminOff = "off"

// Settings is the "protocol" section of the config.
type Settings struct {
	// Listen is the address the HTTP server binds, host:port. On one loopback address the server
	// takes the other too.
	Listen string `yaml:"listen"`
	// AllowRemote lets Listen be a non-loopback address and turns off the Host and
	// Origin checks. Without Identity.Authorize (identity off) the gateway has no
	// authentication: anyone who can reach it can call every read. Every write then needs
	// WriteToken, whatever Listen is (allowWrite), and New refuses to start such a gateway
	// with no WriteToken while a write rpc is listed (atlas/adr/0071).
	AllowRemote bool `yaml:"allow_remote"`
	// AdminListen is a loopback host:port where `ahto serve` runs the admin gateway
	// (NewAdmin) when AllowRemote is set and sign-in is off: it serves P2PService only, so
	// `ahto p2p status` works inside a container. Empty or "off" runs none. It must be a
	// loopback address and not Listen, and the image and the chart never publish it.
	AdminListen string `yaml:"admin_listen"`
	// WriteToken, when set, is required in the Ahto-Write header on every write (a
	// non-read-only rpc) while identity is off, so a loopback gateway without sign-in is
	// not open to any local process or cross-site page that can reach its port. The CLI
	// mints one for a gateway without identity, and for any gateway with AllowRemote, and
	// keeps it under the data dir; set it here to pin a known value. With Identity.Authorize
	// set (identity on) the write gate is off: identity authorizes each call. With AllowRemote
	// a write without sign-in passes only with it, a loopback caller counts as on this machine
	// only with it, and the web app is not handed it. New refuses to start a gateway with
	// AllowRemote, identity off and no token while it lists a write rpc (atlas/adr/0071).
	WriteToken string `yaml:"write_token"`
	// TrustedProxies names the socket peers that are proxies in front of the gateway: IP
	// addresses or CIDR ranges, off by default (empty). With AllowRemote a request whose
	// socket peer lies in the list is never a caller on this machine (Caller.Loopback),
	// even from a loopback address with a loopback Host. Listing 127.0.0.1 takes locality
	// from every program on this machine too, the `ahto` command included (an agent run on
	// this machine is then refused); a proxy that sends a forwarding header needs no entry.
	// It opens nothing: a write still needs sign-in or WriteToken, because the gateway
	// cannot see whether the proxy authenticated its callers (atlas/adr/0071).
	TrustedProxies AddressList `yaml:"trusted_proxies"`
	// SignInPeers names the socket peers whose browser a published port of a container brings to
	// the sign-in routes (/signin/begin and /signin/callback) as if it were on this machine: IP
	// addresses (a /32 or /128 is the same as the bare address), off by default (empty): the
	// Docker bridge's one gateway address, such as 172.17.0.1. A wider range is refused, as it would
	// admit every container on the bridge. It needs AllowRemote (a container's gateway listens on its own address), and it
	// opens only those two routes: the request must still carry a loopback Host and Origin and
	// no forwarding header, and the begin nonce, cookie, state and PKCE verifier decide the rest.
	// It makes no caller Loopback, so it opens no write and no other route (RFC 0059).
	SignInPeers AddressList `yaml:"sign_in_peers"`
	// LocalRoots bounds which folders on this machine a local-folder write may reach:
	// source_add_repository, function_add and the folder picker (source_list_folders).
	// A folder must lie within one of these roots, resolving symlinks so a link cannot
	// escape. Empty (the default) allows any absolute path, so behaviour is unchanged
	// unless set. This is defense in depth behind the write gate and AllowLocalFolders:
	// it caps the blast radius of a leaked write token to the folders named here.
	LocalRoots []string `yaml:"local_roots"`
	// Origins are the web origins (scheme://host[:port]) a gateway open to remote callers
	// accepts passkeys from, besides loopback ones: a passkey is for the host its origin
	// names, so that host must be one this node chose, never one a request claims.
	Origins []string `yaml:"origins"`
	// Services are the gRPC backends, by name. The name starts every tool of the backend.
	Services map[string]Service `yaml:"services"`
	// Rpcs says which rpcs exist for every surface.
	Rpcs Policy `yaml:"rpcs"`
	// Streams bounds what a surface without streaming collects from a server stream.
	Streams Streams `yaml:"streams"`
	// TLS serves HTTPS when set. Unset means plaintext HTTP, with HTTP/2 (h2c) for gRPC.
	TLS TLS `yaml:"tls"`
	// Surfaces turns a surface off or moves it, by surface name: "rest", "mcp",
	// "mcp_sse", "jsonrpc", "openapi", "ws", "graphql", "mqtt", "grpc" (which has no
	// path), or the name of one from Options.Surfaces.
	Surfaces map[string]SurfaceSettings `yaml:"surfaces"`
	// MCP configures the MCP surface.
	MCP MCP `yaml:"mcp"`
	// Limits bound what each client on the network sends: requests, calls and the
	// answers kept for Idempotency-Key (atlas/rfc/0032).
	Limits Limits `yaml:"limits"`
}

// Policy is an allow list and a deny list of globs over rpc names. A glob is tried on
// every name of an rpc: the canonical name ("base.BaseService.Ping"), the short name
// ("base.Ping") and the tool name ("base_ping"). An rpc passes when no Deny glob
// matches it and Allow is empty or one of its globs matches.
type Policy struct {
	Allow []string `yaml:"allow"`
	Deny  []string `yaml:"deny"`
}

// Allows reports whether an rpc with these names passes.
func (p Policy) Allows(names ...string) bool {
	match := func(globs []string) bool {
		for _, g := range globs {
			for _, n := range names {
				if repoglob.Match(g, n) {
					return true
				}
			}
		}
		return false
	}
	return !match(p.Deny) && (len(p.Allow) == 0 || match(p.Allow))
}

func (p Policy) validate(key string) []error {
	var errs []error
	for name, globs := range map[string][]string{"allow": p.Allow, "deny": p.Deny} {
		for _, g := range globs {
			if err := repoglob.Syntax(g); err != nil {
				errs = append(errs, fmt.Errorf("%s.%s %q: %w", key, name, g, err))
			}
		}
	}
	return errs
}

// Streams bounds the collection of a server stream into one answer: the call answers
// when either limit is reached, or when the stream ends.
type Streams struct {
	MaxItems int           `yaml:"max_items"`
	Timeout  time.Duration `yaml:"timeout"`
}

// TLS names the certificate the server shows, as PEM files. Both or neither are set.
// The key stays in its file: it is never part of the config.
type TLS struct {
	CertFile string `yaml:"cert_file"`
	KeyFile  string `yaml:"key_file"`
}

// On is whether a certificate is named.
func (t TLS) On() bool { return t.CertFile != "" }

// Validate refuses one file without the other. It is the one check of the gateway's
// protocol.tls and of the --tls-cert and --tls-key of `ahto query-service`.
func (t TLS) Validate() error {
	if (t.CertFile == "") != (t.KeyFile == "") {
		return errors.New("needs both cert_file and key_file, which go together")
	}
	return nil
}

// SurfaceSettings configures one surface.
type SurfaceSettings struct {
	// Enabled turns the surface off when false. Unset means on.
	Enabled *bool `yaml:"enabled"`
	// Path is where the surface is mounted. Unset means the surface's own path. A path
	// that ends in "/" takes everything below it.
	Path string `yaml:"path"`
}

// Service is one gRPC backend. The connection is plaintext.
type Service struct {
	// Address is the gRPC target, for example "127.0.0.1:50051".
	Address string `yaml:"address"`
	// Descriptors says where the backend's protobuf descriptors come from:
	// "reflection" (the default) asks the backend over gRPC reflection, "embedded" uses
	// the protos compiled into ahto, anything else is the path of a descriptor set file
	// (`buf build -o`, or `protoc --include_imports --include_source_info -o`).
	Descriptors string `yaml:"descriptors"`
	// Timeout bounds one unary call. Zero means DefaultTimeout. Streams have no timeout.
	Timeout time.Duration `yaml:"timeout"`
}

// MCP configures the MCP surface.
type MCP struct {
	// Allow and Deny narrow protocol.rpcs for this surface, in the same way.
	Allow []string `yaml:"allow"`
	Deny  []string `yaml:"deny"`
	// MaxStreamItems and StreamTimeout replace protocol.streams for this surface. Zero
	// means the value of protocol.streams.
	MaxStreamItems int           `yaml:"max_stream_items"`
	StreamTimeout  time.Duration `yaml:"stream_timeout"`
	// Tools overrides what a tool says about itself, by tool name.
	Tools map[string]Tool `yaml:"tools"`
	// Brief lists the tools briefly by default (see briefTool): stdio, and HTTP without
	// ?tools=full. Unset is true: the full list of every tool is about 60 KB, a cost to
	// every session that reads it, and describe_tools gives any tool in full. False lists
	// them in full, and HTTP briefly with ?tools=brief.
	Brief *bool `yaml:"brief"`
	// DefaultTools is what a client that names no ?tools= lists (stdio, and HTTP /mcp):
	// "core" (unset) is the core tools and describe_tools, "all" every tool, and core
	// plus groups (core+task: the core tools and the task group) lists those too. Either way
	// every tool that Allow and Deny keep can be called by name, but a client that calls
	// only listed tools reaches only the list, so a stdio server names its groups here.
	DefaultTools string `yaml:"default_tools"`
}

// brief is Brief, true when unset.
func (m MCP) brief() bool { return m.Brief == nil || *m.Brief }

// defaultView is the view of a client that names no ?tools=: DefaultTools, core when unset.
func (m MCP) defaultView() view {
	def := view{brief: m.brief(), core: m.DefaultTools != DefaultToolsAll}
	if d := m.DefaultTools; d != "" && d != DefaultToolsCore && d != DefaultToolsAll {
		if v, err := parseTools(d, def); err == nil {
			return v
		}
	}
	return def
}

// The values of protocol.mcp.default_tools.
const (
	DefaultToolsCore = "core"
	DefaultToolsAll  = "all"
)

// Tool overrides the listing of one MCP tool. Unset fields keep what the descriptors say.
type Tool struct {
	Title       string `yaml:"title"`
	Description string `yaml:"description"`
	ReadOnly    *bool  `yaml:"read_only"`
	Idempotent  *bool  `yaml:"idempotent"`
	Destructive *bool  `yaml:"destructive"`
	OpenWorld   *bool  `yaml:"open_world"`
}

// SetDefaults fills every unset field.
func (s *Settings) SetDefaults() {
	if s.Listen == "" {
		s.Listen = DefaultListen
	}
	if s.Streams.MaxItems == 0 {
		s.Streams.MaxItems = DefaultMaxStreamItems
	}
	if s.Streams.Timeout == 0 {
		s.Streams.Timeout = DefaultStreamTimeout
	}
	s.Limits.setDefaults()
}

// streams returns the stream limits of a surface.
func (s Settings) streams(surface string) Streams {
	out := s.Streams
	if surface == "mcp" {
		if s.MCP.MaxStreamItems > 0 {
			out.MaxItems = s.MCP.MaxStreamItems
		}
		if s.MCP.StreamTimeout > 0 {
			out.Timeout = s.MCP.StreamTimeout
		}
	}
	return out
}

var serviceName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// Validate reports every problem of the settings at once.
func (s Settings) Validate() error {
	var errs []error
	host, _, err := net.SplitHostPort(s.Listen)
	switch {
	case err != nil:
		errs = append(errs, fmt.Errorf("protocol.listen %q: %w", s.Listen, err))
	case !s.AllowRemote && !loopback.Host(host):
		errs = append(errs, fmt.Errorf("protocol.listen %q is not a loopback address; set protocol.allow_remote to open the gateway to the network (with identity off it has no authentication)", s.Listen))
	}
	if a := s.AdminListen; a != "" && a != AdminOff {
		h, _, err := net.SplitHostPort(a)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("protocol.admin_listen %q: %w", a, err))
		case !loopback.Host(h):
			errs = append(errs, fmt.Errorf("protocol.admin_listen %q is not a loopback address; the admin listener is never open to the network", a))
		case a == s.Listen:
			errs = append(errs, fmt.Errorf("protocol.admin_listen %q is the same as protocol.listen", a))
		}
	}
	if _, err := ParseTrustedProxies(s.TrustedProxies); err != nil {
		errs = append(errs, err)
	}
	if _, err := ParseSignInPeers(s.SignInPeers); err != nil {
		errs = append(errs, err)
	} else if len(s.SignInPeers) > 0 && !s.AllowRemote {
		errs = append(errs, errors.New("protocol.sign_in_peers needs protocol.allow_remote: a gateway without it refuses a peer that is not on this machine before any route"))
	}
	for _, o := range s.Origins {
		if u, err := url.Parse(o); err != nil || u.Scheme == "" || u.Hostname() == "" || u.String() != u.Scheme+"://"+u.Host {
			errs = append(errs, fmt.Errorf("protocol.origins: %q is not an origin, scheme://host[:port]", o))
		}
	}
	for name, svc := range s.Services {
		key := "protocol.services." + name
		if !serviceName.MatchString(name) {
			errs = append(errs, fmt.Errorf("%s: the name must match %s", key, serviceName))
		}
		if name == BaseBackend {
			errs = append(errs, fmt.Errorf("%s: the name is taken by the built-in service", key))
		}
		if svc.Address == "" {
			errs = append(errs, fmt.Errorf("%s.address is empty", key))
		}
		if svc.Timeout < 0 {
			errs = append(errs, fmt.Errorf("%s.timeout is negative", key))
		}
	}
	if s.Streams.MaxItems <= 0 {
		errs = append(errs, errors.New("protocol.streams.max_items must be above 0"))
	}
	if s.Streams.Timeout <= 0 {
		errs = append(errs, errors.New("protocol.streams.timeout must be above 0"))
	}
	if s.MCP.MaxStreamItems < 0 {
		errs = append(errs, errors.New("protocol.mcp.max_stream_items is negative"))
	}
	if s.MCP.StreamTimeout < 0 {
		errs = append(errs, errors.New("protocol.mcp.stream_timeout is negative"))
	}
	if d := s.MCP.DefaultTools; d != "" && d != DefaultToolsCore && d != DefaultToolsAll {
		if v, err := parseTools(d, view{}); err != nil || !v.core {
			errs = append(errs, fmt.Errorf("protocol.mcp.default_tools is %q, not core, all or core plus groups such as core+task", d))
		}
	}
	errs = append(errs, s.Rpcs.validate("protocol.rpcs")...)
	errs = append(errs, Policy{Allow: s.MCP.Allow, Deny: s.MCP.Deny}.validate("protocol.mcp")...)
	if err := s.TLS.Validate(); err != nil {
		errs = append(errs, fmt.Errorf("protocol.tls %w", err))
	}
	for name, sf := range s.Surfaces {
		if sf.Path != "" && !strings.HasPrefix(sf.Path, "/") {
			errs = append(errs, fmt.Errorf("protocol.surfaces.%s.path %q must start with /", name, sf.Path))
		}
	}
	errs = append(errs, s.Limits.validate()...)
	return errors.Join(errs...)
}

// AddressList is a list of addresses that reads from a YAML list or from one text of
// comma- or space-separated entries, so an environment variable can set it:
// AHTO_PROTOCOL_TRUSTED_PROXIES="172.17.0.1,10.0.0.0/8".
type AddressList []string

// UnmarshalYAML reads the list or the text.
func (l *AddressList) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		*l = strings.FieldsFunc(node.Value, func(r rune) bool { return r == ',' || r == ' ' })
		return nil
	}
	var out []string
	if err := node.Decode(&out); err != nil {
		return err
	}
	*l = out
	return nil
}

// ParseTrustedProxies reads protocol.trusted_proxies: each entry an IP address or a CIDR range.
func ParseTrustedProxies(list AddressList) ([]netip.Prefix, error) {
	return parsePeers("protocol.trusted_proxies", list, "the proxy connects from")
}

// ParseSignInPeers reads protocol.sign_in_peers, the same form as trusted_proxies.
func ParseSignInPeers(list AddressList) ([]netip.Prefix, error) {
	return ParsePublishedPeers("protocol.sign_in_peers", list)
}

// ParsePublishedPeers reads the setting field, which names the address a published port of a
// container arrives from: single addresses only.
func ParsePublishedPeers(field string, list AddressList) ([]netip.Prefix, error) {
	out, err := parsePeers(field, list, "the published port arrives from")
	for _, p := range out {
		if err == nil && p.Bits() != p.Addr().BitLen() {
			err = fmt.Errorf("%s: %q is a range; list the one gateway address (for example 172.17.0.1/32): a range admits every container in it", field, p)
		}
	}
	return out, err
}

// parsePeers reads a list of socket addresses, each an IP address or a CIDR range, none of
// them matching every address.
func parsePeers(field string, list AddressList, what string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, e := range list {
		e = strings.TrimSpace(e)
		p, err := netip.ParsePrefix(e)
		if err != nil {
			a, aerr := netip.ParseAddr(e)
			if aerr != nil {
				return nil, fmt.Errorf("%s: %q is not an IP address or a CIDR range", field, e)
			}
			p = netip.PrefixFrom(a, a.BitLen())
		}
		if p.Bits() == 0 {
			return nil, fmt.Errorf("%s: %q matches every address; list the address %s instead", field, e, what)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

// LoopbackAddr reports whether a host:port names this machine: for code outside src that
// cannot import the loopback check itself.
func LoopbackAddr(addr string) bool { return loopback.Addr(addr) }

// LoopbackOrigin reports whether an Origin header names this machine.
func LoopbackOrigin(origin string) bool {
	u, err := url.Parse(origin)
	return err == nil && loopback.Host(u.Hostname())
}

// OwnOrigin reports whether an Origin names the host and port the request was sent to. A WebSocket
// upgrade is not bound by CORS: the browser lets a page on any loopback port open one and read it, so
// the guard asks for the page to come from the gateway itself. A write that carries the session cookie
// asks the same (sessionWriteRefused); the scheme is not compared, as a proxy may end TLS. A port the
// scheme implies (80 for http, 443 for https) is the same with or without it, so an Origin without a
// port matches a Host with the default port and the other way round; the host name is compared in
// lower case and an IPv6 host in brackets is one host.
func OwnOrigin(origin, host string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || host == "" {
		return false
	}
	if u.Host == host {
		return true
	}
	def := "80"
	if u.Scheme == "https" {
		def = "443"
	}
	op := cmp.Or(u.Port(), def)
	h, hp, err := net.SplitHostPort(host)
	if err != nil { // no port: the default of the Origin's scheme
		h, hp = strings.Trim(host, "[]"), def
	}
	return strings.EqualFold(u.Hostname(), h) && op == hp
}

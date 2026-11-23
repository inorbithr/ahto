// Package protocol is the gateway: it puts every rpc of every registered gRPC backend
// behind MCP (streamable HTTP at /mcp) and REST (the google.api.http routes, with
// server-sent events for streams). It is driven by protobuf descriptors, so a backend
// needs no code here.
//
// There is no authentication. The gateway is meant to run on the machine of the person
// using it, listens on loopback unless told otherwise, and forwards calls as they come.
package protocol

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"path"
	"regexp"
	"time"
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

// Settings is the "protocol" section of the config.
type Settings struct {
	// Listen is the address the HTTP server binds, host:port.
	Listen string `yaml:"listen"`
	// AllowRemote lets Listen be a non-loopback address and turns off the Host and
	// Origin checks. The gateway has no authentication: anyone who can reach it can
	// call every backend.
	AllowRemote bool `yaml:"allow_remote"`
	// Services are the gRPC backends, by name. The name starts every tool of the backend.
	Services map[string]Service `yaml:"services"`
	// MCP configures the MCP surface.
	MCP MCP `yaml:"mcp"`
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
	// Allow and Deny are globs over tool names ("base_*"). A tool is listed when no Deny
	// glob matches it and Allow is empty or one of its globs matches.
	Allow []string `yaml:"allow"`
	Deny  []string `yaml:"deny"`
	// MaxStreamItems and StreamTimeout bound what a tool call collects from a server
	// stream: the call answers when either is reached, or when the stream ends.
	MaxStreamItems int           `yaml:"max_stream_items"`
	StreamTimeout  time.Duration `yaml:"stream_timeout"`
	// Tools overrides what a tool says about itself, by tool name.
	Tools map[string]Tool `yaml:"tools"`
}

// Tool overrides the listing of one MCP tool. Unset fields keep what the descriptors say.
type Tool struct {
	Title       string `yaml:"title"`
	Description string `yaml:"description"`
	ReadOnly    *bool  `yaml:"read_only"`
	Idempotent  *bool  `yaml:"idempotent"`
	Destructive *bool  `yaml:"destructive"`
}

// SetDefaults fills every unset field.
func (s *Settings) SetDefaults() {
	if s.Listen == "" {
		s.Listen = DefaultListen
	}
	if s.MCP.MaxStreamItems == 0 {
		s.MCP.MaxStreamItems = DefaultMaxStreamItems
	}
	if s.MCP.StreamTimeout == 0 {
		s.MCP.StreamTimeout = DefaultStreamTimeout
	}
}

var serviceName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// Validate reports every problem of the settings at once.
func (s Settings) Validate() error {
	var errs []error
	host, _, err := net.SplitHostPort(s.Listen)
	switch {
	case err != nil:
		errs = append(errs, fmt.Errorf("protocol.listen %q: %w", s.Listen, err))
	case !s.AllowRemote && !loopback(host):
		errs = append(errs, fmt.Errorf("protocol.listen %q is not a loopback address; the gateway has no authentication, set protocol.allow_remote to accept that", s.Listen))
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
	if s.MCP.MaxStreamItems <= 0 {
		errs = append(errs, errors.New("protocol.mcp.max_stream_items must be above 0"))
	}
	if s.MCP.StreamTimeout <= 0 {
		errs = append(errs, errors.New("protocol.mcp.stream_timeout must be above 0"))
	}
	for key, globs := range map[string][]string{"allow": s.MCP.Allow, "deny": s.MCP.Deny} {
		for _, g := range globs {
			if _, err := path.Match(g, ""); err != nil {
				errs = append(errs, fmt.Errorf("protocol.mcp.%s %q: %w", key, g, err))
			}
		}
	}
	return errors.Join(errs...)
}

// loopback reports whether a host is this machine: "localhost" or a loopback IP.
func loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// loopbackHost is loopback for a Host header, which may carry a port.
func loopbackHost(hostport string) bool {
	if host, _, err := net.SplitHostPort(hostport); err == nil {
		return loopback(host)
	}
	return loopback(hostport)
}

// loopbackOrigin is loopback for an Origin header.
func loopbackOrigin(origin string) bool {
	u, err := url.Parse(origin)
	return err == nil && loopback(u.Hostname())
}

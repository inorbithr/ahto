// Package runas is the one place that knows how ahto starts an agent's program as another
// user (agents.run_as). The gateway holds no file capabilities; it starts the small helper
// ahto-runas (entrypoint/runas), which alone holds CAP_SETUID and CAP_SETGID, switches to
// the run user, and runs the program there. This file is what both sides share: the helper's
// name and its argument protocol, the placeholder the gateway puts for the private MCP
// config, and the variables the helper never takes from the gateway. The helper itself is
// helper_linux.go. The package links the standard library only, so the helper stays tiny.
package runas

import (
	"slices"
	"strings"
)

const (
	// Helper is the program the gateway starts; it is found on PATH.
	Helper = "ahto-runas"
	// ConfigFile names the one user the helper may switch to. It must be owned by root and
	// not writable by others, so the gateway cannot widen it.
	ConfigFile = "/etc/ahto/runas"
	// MCPConfig is the argument value the helper replaces with the path of the private MCP
	// config it makes from the file descriptor MCPFd (a pipe the gateway fills).
	MCPConfig = "{{ahto-runas-mcp-config}}"
	// MCPFd is the descriptor the helper reads the MCP config from, when asked to.
	MCPFd = 3
)

// Options is how the gateway asks the helper to run a program.
type Options struct {
	User       string // the run user; the helper refuses any other than the one ConfigFile names
	Cwd        string // the program's working folder; empty makes one in the run's scratch folder
	HasMCP     bool   // the gateway writes the MCP config JSON to MCPFd; the program's args hold MCPConfig
	Program    string // an absolute path
	ProgramArg []string
}

// Argv is the helper's command line for o, without the helper's own name.
func Argv(o Options) []string {
	a := []string{"--user", o.User}
	if o.Cwd != "" {
		a = append(a, "--cwd", o.Cwd)
	}
	if o.HasMCP {
		a = append(a, "--mcp-fd")
	}
	a = append(a, "--", o.Program)
	return append(a, o.ProgramArg...)
}

// Denied reports whether the environment variable key is never passed to the program as
// the gateway set it: the identity and folders are the helper's to set, and the loader
// variables would let the gateway's environment run code in the program.
func Denied(key string) bool {
	switch key {
	case "HOME", "USER", "LOGNAME", "PATH", "TMPDIR", "TMP", "TEMP", "CLAUDE_CONFIG_DIR",
		"GCONV_PATH", "LOCPATH", "NLSPATH", "HOSTALIASES", "RES_OPTIONS":
		return true
	}
	return strings.HasPrefix(key, "XDG_") || strings.HasPrefix(key, "LD_") || strings.HasPrefix(key, "DYLD_")
}

// Filter is env without the Denied variables.
func Filter(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return Denied(k)
	})
}

// FixedPath is the PATH of the program: the system's, never the gateway's.
const FixedPath = "/usr/local/bin:/usr/bin:/bin"

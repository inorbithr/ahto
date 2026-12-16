// Package lakedir holds the names of a lake's directory that a program needs without
// opening the lake: where the default lake is, the LAKE marker, the current manifest's
// pointer and the cache folder. It imports only the standard library and two small
// internal packages that do too (atomicfile, datadir), so the `ahto` start path finds a
// lake with the same code as package lake (atlas/studies/0008).
package lakedir

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/inorbithr/ahto/src/internal/atomicfile"
	"github.com/inorbithr/ahto/src/internal/datadir"
)

// Names relative to the lake directory (atlas/rfc/0004, Storage layout).
const (
	// Marker is the LAKE file: {"lake_id": ..., "format": ...}.
	Marker = "LAKE"
	// Current names the published manifest, as ManifestName and a newline.
	Current = "manifest/current"
	// Cache holds files any ahto may rebuild from the lake, such as listings of trees.
	// Recovery does not look in it.
	Cache = "cache"
)

// Default is the lake directory when the config names none: $XDG_DATA_HOME/ahto/lake,
// else $HOME/.local/share/ahto/lake; "" when neither is set.
func Default() string { return datadir.Join("lake") }

// State is elem below ahto's state folder, for logs and pid files ($XDG_STATE_HOME/ahto,
// else $HOME/.local/state/ahto); "" when neither is set.
func State(elem ...string) string { return datadir.State(elem...) }

// DefaultWriteToken is the write token file beside the default lake, "" when there is no
// data dir. It is the one place that derives the path from the data folder.
func DefaultWriteToken() string { return datadir.Join("write-token") }

// Bundles is the folder a downloaded lake with the given prefix (such as "crawls/ahto")
// is installed in by default, below the data folder; "" when there is no data dir.
func Bundles(prefix string) string {
	return datadir.Join("bundles", filepath.FromSlash(prefix))
}

// WriteToken is the file beside a lake that keeps the write token a loopback gateway
// without identity requires in the Ahto-Write header (atlas/studies/0036): the gateway
// mints it, and a client on the same machine, such as the bench, reads it.
func WriteToken(lake string) string { return filepath.Join(filepath.Dir(lake), "write-token") }

// ReadWriteToken is the write token kept beside lake, or "" when there is none yet.
func ReadWriteToken(lake string) string { return ReadToken(WriteToken(lake)) }

// ReadToken is the write token in the file at path, or "" when there is none.
func ReadToken(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// ReadOrMintToken is the write token in the file at path, or the one mint returns,
// written there once (0600, its folder 0700). A file that is there, even a symlink to
// another folder, is read as ReadToken reads it. minted says this call wrote it. Two callers
// that race on a new file end up with the same token.
func ReadOrMintToken(path string, mint func() string) (token string, minted bool, err error) {
	if t := ReadToken(path); t != "" {
		return t, false, nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", false, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = root.Close() }()
	return atomicfile.SecretText(root, filepath.Base(path), mint)
}

// ManifestName is the file name of the manifest with sequence number seq.
func ManifestName(seq int64) string { return fmt.Sprintf("m-%08d.json", seq) }

// DefaultMCPSession is the file that keeps the gateway session `ahto mcp-headers` signed in
// with, so the next call reuses it, "" when there is no data dir.
func DefaultMCPSession() string { return datadir.Join("mcp-session") }

// DefaultMemberSession is DefaultMCPSession for the agent credential (`ahto mcp-headers
// --member`): the session of a member who may only read, kept apart from the owner's.
func DefaultMemberSession() string { return AgentSession("member") }

// AgentSession is the session file of the agent credential key names (an identity
// AgentGrants key: member, a preset or a list's hash), "" when there is no data dir.
func AgentSession(key string) string { return datadir.Join("mcp-session-" + key) }

// MCPProxyCache is the file where `ahto mcp-proxy` keeps the last tool list the gateway gave
// it (no secret in it), so a proxy started while the gateway is down can still answer
// tools/list. key names the gateway address and role; "" when there is no data dir.
func MCPProxyCache(key string) string { return datadir.Join("mcp-proxy", "tools-"+key+".json") }

// WriteAtomic replaces path with b (0600) so a reader never sees half of it; the folder is
// made when it is missing.
func WriteAtomic(path string, b []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // a folder needs the execute bit; // MkdirAll leaves an existing folder's mode as it was
		return err
	}
	return atomicfile.Write(path, b)
}

// ReadRegular reads path unless it is a symlink or another file that is not a regular one, so
// a link planted in a folder cannot make a cache read another file.
func ReadRegular(path string) ([]byte, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	return os.ReadFile(path)
}

// DefaultAgentKey is the device key of the member credential coding agents sign in with
// (0600). `ahto setup` does not make it: the first `ahto mcp-headers --member` or
// `ahto mcp-proxy --member` call does. "" when there is no data dir.
func DefaultAgentKey() string { return AgentKey("member") }

// AgentKey is the device key of the agent credential key names: agent-key for member, as
// before presets, else agent-key-<key>.
func AgentKey(key string) string {
	if key == "member" {
		return datadir.Join("agent-key")
	}
	return datadir.Join("agent-key-" + key)
}

// Package hidden is the one rule for what a public gateway leaves out of an answer for a
// caller who is not an admin: where the server keeps its files, the address it listens on
// and where it reads a token from (ADR 0005). GetInfo and the settings list both use it.
package hidden

import (
	"strings"
)

// Reason is what a hidden row says, so a page can tell why the value is blank.
const Reason = "hidden on a public server"

// OnPublic says why the setting key, with the value it holds as text, is blanked for a
// caller who is not an admin on a public gateway: Reason, or "" when it may be shown. A
// key is hidden by its name (a directory, a path, a file, a listen address, a socket, the
// place a token is read from) or by its value (an absolute path).
func OnPublic(key, value string) string {
	parts := strings.Split(key, ".")
	last := parts[len(parts)-1]
	switch {
	case strings.HasSuffix(last, "listen"), last == "addr", last == "address", last == "host_socket",
		last == "dir", strings.HasSuffix(last, "_dir"), last == "directory", last == "temp_directory",
		last == "path", last == "paths", strings.HasSuffix(last, "_path"),
		strings.HasSuffix(last, "_file"), strings.HasSuffix(last, "_env"), strings.HasSuffix(last, "_command"),
		strings.HasPrefix(last, "token_"):
		return Reason
	}
	for _, p := range parts[:len(parts)-1] {
		if p == "token" { // tasks.issues.token.env, .file, .command: where the token comes from
			return Reason
		}
	}
	if path(value) {
		return Reason
	}
	return ""
}

// path reports a value that is, or lists, an absolute path: /x, ~/x, C:\x.
func path(v string) bool {
	for _, f := range strings.FieldsFunc(v, func(r rune) bool { return r == ' ' || r == ',' || r == '[' || r == ']' || r == '\'' || r == '"' }) {
		switch {
		case strings.HasPrefix(f, "/"), strings.HasPrefix(f, "~/"), f == "~":
			return true
		case len(f) > 2 && f[1] == ':' && (f[2] == '\\' || f[2] == '/') && (f[0]|0x20 >= 'a' && f[0]|0x20 <= 'z'):
			return true
		}
	}
	return false
}

// Package git runs the real git binary as a child process for the crawler: version
// checks, ls-remote, a bare mirror per repository, fetch, rev-list and cat-file. It does
// not link a Git library (atlas/rfc/0004, decision 1).
//
// Every child process gets an environment built from scratch (no GIT_* variable of the
// parent reaches it), no system or user config, a fixed set of -c settings that turn off
// hooks, risky protocols, fsmonitor and automatic maintenance, its own process group and
// a timeout. Repositories and URLs are untrusted input: see Runner.
//
// Everything that may hold a URL goes through Redact before it is logged or returned
// in an error.
package git

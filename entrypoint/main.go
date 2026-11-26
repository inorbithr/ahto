// Command ahto is the front of ahto. It answers `ahto files` itself when the lake's cache
// holds that listing for the lake's current manifest, and otherwise runs ahto-engine, the
// binary next to it with DuckDB and every command, with the same arguments and
// environment. Starting the engine costs about 0.1 s (process, package init, DuckDB and
// the lake's views); this binary links only the standard library and starts in a few
// milliseconds, so a listing it has seen is as fast as `git ls-tree` (atlas/studies/0008).
//
// It answers only the plainest form of the command and leaves every other form to the
// engine: global --lake and --env (or -e), then `files` with --repo, --at and --output
// (or -o) and at most one path prefix, each flag at most once, no --config and no AHTO_*
// variable but AHTO_LAKE_DIR and AHTO_ENV.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"

	"github.com/0x19/ahto/src/check"
	"github.com/0x19/ahto/src/filelist"
	"github.com/0x19/ahto/src/lake/lakedir"
	"github.com/0x19/ahto/src/records"
)

// version is set at build time with -ldflags "-X main.version=...", the same as the
// engine's. The cache is keyed on it, so a listing saved by another build is not used.
var version = "dev"

// environments are the values of --env and AHTO_ENV (config.Environments; a test keeps
// them equal).
var environments = []string{"development", "test", "staging", "production"}

func main() {
	// The front lives for a few milliseconds and allocates about three times the listing,
	// so collecting garbage only costs time: the collector runs only near a limit no
	// listing reaches.
	debug.SetGCPercent(-1)
	debug.SetMemoryLimit(512 << 20)
	// `ahto check` needs no DuckDB, so CI runs it from this binary without building the
	// engine (src/check).
	if len(os.Args) > 1 && os.Args[1] == "check" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		code := check.Main(ctx, os.Args[2:], os.Stdout, os.Stderr)
		stop()
		os.Exit(code)
	}
	if req, ok := parse(os.Args[1:], os.Environ()); ok {
		if done, err := answer(req); done {
			if err != nil {
				fmt.Fprintln(os.Stderr, "ahto:", err)
				os.Exit(1)
			}
			return
		}
	}
	engine, err := enginePath()
	if err == nil {
		err = run(engine, os.Args, os.Environ())
	}
	fmt.Fprintln(os.Stderr, "ahto:", err)
	os.Exit(1)
}

// request is a `files` command the front may answer.
type request struct {
	lake, repo, at, output, prefix string
}

// parse reads args (without the program name) and env as the front's one command, and
// reports false for anything else.
func parse(args, env []string) (request, bool) {
	req := request{output: "text"}
	lake := ""
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		switch {
		case !strings.HasPrefix(name, "AHTO_"):
		case name == "AHTO_LAKE_DIR":
			lake = value
		case name == "AHTO_ENV":
			if value != "" && !slices.Contains(environments, value) {
				return req, false
			}
		default:
			return req, false
		}
	}
	seen := map[string]bool{}
	// flag reads one flag at args[i] from names and returns its value and the next index.
	flag := func(i int, names ...string) (string, int, bool) {
		a := args[i]
		for _, n := range names {
			var v string
			next := i + 1
			switch {
			case a == n && i+1 < len(args):
				v, next = args[i+1], i+2
			case strings.HasPrefix(a, n+"="):
				v = a[len(n)+1:]
			default:
				continue
			}
			if seen[names[0]] || strings.HasPrefix(v, "-") {
				return "", 0, false
			}
			seen[names[0]] = true
			return v, next, true
		}
		return "", 0, false
	}
	i := 0
	for i < len(args) && args[i] != "files" {
		if v, next, ok := flag(i, "--lake"); ok && v != "" {
			lake, i = v, next
			continue
		}
		if v, next, ok := flag(i, "--env", "-e"); ok && slices.Contains(environments, v) {
			i = next
			continue
		}
		return req, false
	}
	if i == len(args) {
		return req, false
	}
	prefix := false
	for i++; i < len(args); {
		var ok bool
		switch a := args[i]; {
		case prefix:
			return req, false // flags after the prefix, or a second prefix
		case !strings.HasPrefix(a, "-"):
			req.prefix, prefix, i = a, true, i+1
		case strings.HasPrefix(a, "--repo"):
			if req.repo, i, ok = flag(i, "--repo"); !ok {
				return req, false
			}
		case strings.HasPrefix(a, "--at"):
			if req.at, i, ok = flag(i, "--at"); !ok {
				return req, false
			}
		default:
			if req.output, i, ok = flag(i, "--output", "-o"); !ok || !slices.Contains(records.Formats, req.output) {
				return req, false
			}
		}
	}
	if lake == "" {
		lake = lakedir.Default()
	}
	req.lake = lake
	return req, lake != "" && version != "dev"
}

// answer prints the listing of req from the cache, and reports false when the cache does
// not hold it for the lake as it is now.
func answer(req request) (bool, error) {
	files, ok := cached(req)
	if !ok {
		return false, nil
	}
	w := bufio.NewWriterSize(os.Stdout, 64<<10)
	if err := filelist.Write(w, req.output, filelist.Filter(files, req.prefix)); err != nil {
		return true, err
	}
	return true, w.Flush()
}

// cached is the listing of req in the cache, when it holds one for the lake as it is now.
// Any failure to read it is a miss: the engine lists the tree and reports real errors.
func cached(req request) ([]filelist.File, bool) {
	stamp, err := filelist.CurrentStamp(req.lake, version)
	if err != nil {
		return nil, false
	}
	files, err := filelist.Load(req.lake, stamp, filelist.Key(req.repo, req.at))
	return files, err == nil
}

// enginePath is ahto-engine next to this binary: the name of this binary with "ahto"
// replaced by "ahto-engine" (ahto-linux-amd64 runs ahto-engine-linux-amd64), or
// ahto-engine when the name does not start with "ahto". A symlink to this binary finds
// the engine next to the file it points at.
func enginePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	name := filepath.Base(exe)
	engine := "ahto-engine"
	if rest, ok := strings.CutPrefix(name, "ahto"); ok {
		engine += rest
	}
	dirs := []string{filepath.Dir(exe)}
	if real, err := filepath.EvalSymlinks(exe); err == nil && filepath.Dir(real) != dirs[0] {
		dirs = append(dirs, filepath.Dir(real))
	}
	for _, d := range dirs {
		p := filepath.Join(d, engine)
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
			return p, nil
		}
	}
	return "", errors.New("the engine " + engine + " is not next to " + exe + "; install both binaries")
}

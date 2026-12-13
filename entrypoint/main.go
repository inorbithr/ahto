//go:build !ahto_light

// Command ahto is ahto, one binary: it hands the arguments to package cli. Before that it
// answers `ahto files` from the lake's cache when the cache holds that listing for the
// lake's current manifest, which skips opening DuckDB and the lake's views
// (atlas/studies/0008, atlas/adr/0008).
//
// The cache answers only the plainest form of the command and leaves every other form to
// cli: global --lake and --env (or -e), then `files` with --repo, --at and --output (or -o)
// and at most one path prefix, each flag at most once, no --config and no AHTO_* variable
// but AHTO_LAKE_DIR and AHTO_ENV.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"syscall"

	"github.com/inorbithr/ahto/cli"
	"github.com/inorbithr/ahto/src/filelist"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/lakedir"
	"github.com/inorbithr/ahto/src/records"
	"github.com/inorbithr/ahto/src/source"
	"github.com/inorbithr/ahto/src/upgrade"
	"github.com/rs/zerolog/log"
)

// version is set at build time with -ldflags "-X main.version=...". The listing cache is
// keyed on it, so a listing saved by another build is not used.
var version = "dev"

// environments are the values of --env and AHTO_ENV (config.Environments; a test keeps
// them equal).
var environments = []string{"development", "test", "staging", "production"}

func main() {
	if source.RunQueryWorker(os.Args) {
		return // this process was a query worker (src/source/isolate.go)
	}
	upgrade.RemoveOld() // Windows only: the exe an upgrade moved aside (#625)
	if req, ok := parse(os.Args[1:], os.Environ()); ok {
		if done, err := answer(req); done {
			if err != nil {
				fmt.Fprintln(os.Stderr, "ahto:", err)
				os.Exit(1)
			}
			return
		}
	}
	os.Exit(run())
}

// run is cli.Run with the end of the process logged: the signal that stopped it, the exit
// code, or a panic with its stack (issue 1334). A worker child never gets here.
func run() int {
	return runWith(os.Args, func(ctx context.Context) error { return cli.Run(ctx, os.Args, version) })
}

// runWith runs fn under the signal context and returns the exit code, logging the end.
func runWith(args []string, fn func(context.Context) error) (code int) {
	defer func() {
		if v := recover(); v != nil {
			code = cli.LogPanic(log.Logger, v)
		}
	}()
	ctx, stop := cli.SignalContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop() // also after a panic, so the signal watch never outlives the run
	err := fn(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ahto:", err)
	}
	if !cli.IsServe(args[1:]) {
		return exitCode(err)
	}
	return cli.Ended(ctx, log.Logger, err, errors.Is(err, lake.ErrLocked))
}

// exitCode is the exit code of a command that is not the gateway: 75 (EX_TEMPFAIL) when
// another crawl holds the lake (atlas/rfc/0004, CLI), 1 for any other error.
func exitCode(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, lake.ErrLocked):
		return 75
	}
	return 1
}

// request is a `files` command the cache may answer.
type request struct {
	lake, repo, at, output, prefix string
}

// parse reads args (without the program name) and env as the one command the cache answers, and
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
// Any failure to read it is a miss: cli lists the tree and reports real errors.
func cached(req request) ([]filelist.File, bool) {
	if namesLocations(cli.SavedFile(cli.EnvPrefix, "")) {
		return nil, false
	}
	stamp, err := filelist.CurrentStamp(req.lake, version)
	if err != nil {
		return nil, false
	}
	files, err := filelist.Load(req.lake, stamp, filelist.Key(req.repo, req.at))
	return files, err == nil
}

// namesLocations reports whether the saved settings file may name lake locations. A
// listing then reads every lake (query.OpenLakes), and the cache's stamp holds only
// lake.dir's manifest, so cli answers. The check is a plain line scan: a false yes only
// costs the cache.
func namesLocations(file string) bool {
	if file == "" {
		return false
	}
	data, err := os.ReadFile(file) //nolint:gosec // G304: the user's own settings file
	if err != nil {
		return false
	}
	for line := range strings.Lines(string(data)) {
		if strings.HasPrefix(strings.TrimSpace(line), "locations:") {
			return true
		}
	}
	return false
}

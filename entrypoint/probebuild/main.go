// Command probebuild puts probe sites into a Go build (atlas/prd/0005).
//
//	go build -toolexec probebuild ./...         the wrapper: rewrites the main module's packages
//	probebuild publish -receiver 127.0.0.1:4318 -service shop -version v1.2.0 [-trimpath] [packages]
//
// The wrapper's config is by environment (AHTO_PROBE_PACKAGES, AHTO_PROBE_MODULE), because
// the compiler's own flags follow the tool path. publish sends the build's site table to
// the gateway, so a probe on a line with no site is refused and the code view shows the
// lines that can be probed. See src/debug/rewrite/toolexec.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/inorbithr/ahto/src/debug/rewrite/toolexec"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "publish" {
		os.Exit(publish(os.Args[2:]))
	}
	os.Exit(toolexec.Run(toolexec.FromEnv(), os.Args[1:], os.Stdout, os.Stderr))
}

func publish(args []string) int {
	fs := flag.NewFlagSet("publish", flag.ContinueOnError)
	receiver := fs.String("receiver", "127.0.0.1:4318", "the gateway's --otlp-listen address")
	service := fs.String("service", "", "service.name of the build")
	version := fs.String("version", "", "service.version of the build")
	revision := fs.String("revision", "", "vcs.revision of the build; HEAD of the module directory when empty")
	trim := fs.Bool("trimpath", false, "the build uses -trimpath")
	dir := fs.String("C", ".", "the module directory")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *service == "" || *version == "" {
		fmt.Fprintln(os.Stderr, "probebuild publish: -service and -version are required")
		return 2
	}
	ctx := context.Background()
	sites, err := toolexec.BuildSites(ctx, toolexec.FromEnv(), *dir, fs.Args(), *trim)
	if err == nil {
		if *revision == "" {
			// Without git, or a commit, the table says none, and the gateway takes it all the same.
			out, _ := exec.CommandContext(ctx, "git", "-C", *dir, "rev-parse", "HEAD").Output() //nolint:gosec // the directory the caller builds
			*revision = strings.TrimSpace(string(out))
		}
		err = toolexec.Publish(ctx, *receiver, *service, *version, *revision, sites)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "probebuild publish:", err)
		return 1
	}
	fmt.Printf("probebuild publish: %d sites sent for %s %s\n", len(sites), *service, *version)
	return 0
}

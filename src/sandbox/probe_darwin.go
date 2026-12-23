package sandbox

import (
	"context"
	"fmt"
	"os"
	"time"
)

// sandboxExec is where macOS keeps sandbox-exec; it is found by path, not by PATH, so the
// answer does not depend on the caller's environment.
const sandboxExec = "/usr/bin/sandbox-exec"

// selfTestProfile restricts something real (the network) so that a build that parses the
// profile but ignores it would still pass; the program it runs, /usr/bin/true, needs none.
const selfTestProfile = "(version 1)(allow default)(deny network*)"

func hostItems() []Item { return []Item{seatbeltProbe(sandboxExec, "/usr/bin/true")} }

// seatbeltProbe finds sandbox-exec and runs prog under the minimal self-test profile.
func seatbeltProbe(tool, prog string) Item {
	if _, err := os.Stat(tool); err != nil {
		return missing(ItemSeatbelt, tool+" does not exist (macOS removed it, or this is not macOS)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := runSandboxExec(ctx, tool, prog)
	if err != nil {
		msg := err.Error()
		if len(out) > 0 {
			msg += ": " + string(out[:min(len(out), 200)])
		}
		return missing(ItemSeatbelt, "sandbox-exec exists but the self-test profile failed to run "+prog+": "+msg)
	}
	return ok(ItemSeatbelt, "sandbox-exec", "sandbox-exec ran "+prog+" under a minimal profile")
}

// runSandboxExec runs prog under the minimal profile, which also fails inside another
// sandbox.
func runSandboxExec(ctx context.Context, tool, prog string) ([]byte, error) {
	cmd, found := probeCommand(ctx, []string{tool}, "-p", selfTestProfile, prog)
	if !found {
		return nil, fmt.Errorf("%s: %w", tool, os.ErrNotExist)
	}
	return cmd.CombinedOutput()
}

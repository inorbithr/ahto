package history

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/inorbithr/ahto/src/agent"
)

// ErrNotServed is a gateway whose MCP does not serve the task's cut: it holds the fix commit,
// or lacks the base (RFC 0031, issue 1355).
var ErrNotServed = errors.New("the gateway does not serve the task's cut lake")

// ErrProbeAuth is a gateway that wants an ahto session. The real run's route sends one
// (the per-run credential); the probe does not, so on an identity-on gateway it can prove
// nothing and refuses with this error rather than failing silently.
var ErrProbeAuth = errors.New("the gateway refused the probe's unauthenticated MCP call")

// ProbeServed proves what the with-ahto run's MCP reads before the run starts. It connects
// to the gateway at base the way the sandbox's /ahto/ route does (agent.MCPUpstream: the
// loopback /mcp, ?tools=core&repo=&pin=1) and asks source_get_commit twice: the base must be
// present and the fix must be absent. Anything else is ErrNotServed. The probe sends no ahto
// session, so it needs a scratch gateway with identity off (ErrProbeAuth otherwise). A gateway that cannot
// be reached is its own error, never a pass. base is the gateway that runs the sandbox
// (the scratch peer's own loopback address): the run's route is built from that same address.
func ProbeServed(ctx context.Context, base, repo, baseOID, fixOID string) error {
	up := agent.MCPUpstream(base, repo)
	path, q, _ := strings.Cut(up, "?")
	endpoint := path + "/mcp?" + q
	has := func(oid string) (bool, error) {
		text, isErr, err := mcpCall(ctx, endpoint, "source_get_commit", map[string]any{"repo": repo, "commit": oid})
		if err != nil {
			if m := strings.ToLower(err.Error()); strings.Contains(m, "401") || strings.Contains(m, "403") || strings.Contains(m, "unauthorized") || strings.Contains(m, "forbidden") {
				return false, fmt.Errorf("probing the MCP at %s: %w (the probe sends no ahto session: it needs a gateway with identity off): %w", base, ErrProbeAuth, err)
			}
			return false, fmt.Errorf("probing the MCP at %s: %w", base, err)
		}
		return !isErr && strings.Contains(strings.ToLower(text), strings.ToLower(oid)), nil
	}
	if ok, err := has(baseOID); err != nil {
		return err
	} else if !ok {
		return fmt.Errorf("%w: the base %s is absent", ErrNotServed, baseOID)
	}
	if ok, err := has(fixOID); err != nil {
		return err
	} else if ok {
		return fmt.Errorf("%w: the fix %s is present", ErrNotServed, fixOID)
	}
	return nil
}

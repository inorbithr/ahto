package history

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/inorbithr/ahto/src/agent"
)

// ErrNotServed is a gateway whose MCP does not serve the task's cut: it holds the fix commit,
// or lacks the base (RFC 0031, issue 1355).
var ErrNotServed = errors.New("the gateway does not serve the task's cut lake")

// ProbeServed proves what the with-ahto run's MCP reads before the run starts. It connects
// to the gateway at base the way the sandbox's /ahto/ route does (agent.MCPUpstream: the
// loopback /mcp, ?tools=core&repo=&pin=1) and asks source_get_commit twice: the base must be
// present and the fix must be absent. Anything else is ErrNotServed. A gateway that cannot
// be reached is its own error, never a pass. base is the gateway that runs the sandbox
// (the scratch peer's own loopback address): the run's route is built from that same address.
func ProbeServed(ctx context.Context, base, repo, baseOID, fixOID string) error {
	up := agent.MCPUpstream(base, repo)
	path, q, _ := strings.Cut(up, "?")
	client := mcp.NewClient(&mcp.Implementation{Name: "bench-history-probe", Version: "1"}, nil)
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: path + "/mcp?" + q}, nil)
	if err != nil {
		return fmt.Errorf("probing the MCP at %s: %w", base, err)
	}
	defer func() { _ = cs.Close() }()
	has := func(oid string) (bool, error) {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "source_get_commit", Arguments: map[string]any{"repo": repo, "commit": oid}})
		if err != nil {
			return false, fmt.Errorf("source_get_commit %s: %w", oid, err)
		}
		if res.IsError {
			return false, nil
		}
		for _, c := range res.Content {
			if t, ok := c.(*mcp.TextContent); ok && strings.Contains(strings.ToLower(t.Text), strings.ToLower(oid)) {
				return true, nil
			}
		}
		return false, nil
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

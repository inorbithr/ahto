package history

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"go.yaml.in/yaml/v4"

	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/scratchgw"
)

// servedPeer is a gateway that serves one task's cut and runs the with-ahto run: its gRPC
// client, and how to stop it. Stop kills the process and waits for it.
type servedPeer struct {
	client RunStreamer
	stop   func()
}

// startScratch is the default Launch (RFC 0031, issue 1355): `Bin serve` on a free loopback
// port with XDG_DATA_HOME=dir, so its lake is the cut at dir/ahto/lake, the query and search
// memory limits of any local serve, and a config that names the scratch gateway itself as the
// peer the run is sent to. It waits for /readyz, proves with ProbeServed that the gateway
// serves the base and not the fix, and dials it. Any failure after the process started kills
// and waits for it first.
func startScratch(ctx context.Context, fp FixPeer, dir string, t Task) (sp *servedPeer, err error) {
	addr, err := scratchgw.FreeAddr(ctx)
	if err != nil {
		return nil, err
	}
	if fp.P2PDir != "" {
		if err := copyDir(fp.P2PDir, filepath.Join(dir, "ahto", "p2p")); err != nil {
			return nil, fmt.Errorf("copying the peer's node keys: %w", err)
		}
	}
	overlay := filepath.Join(dir, "scratch-peer.yaml")
	doc := map[string]any{"agents": map[string]any{"dispatch": map[string]any{"peers": map[string]any{
		fp.Peer: map[string]any{"url": "http://" + addr, "peer_id": fp.PeerID},
	}}}}
	b, err := yaml.Marshal(doc)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(overlay, b, 0o600); err != nil {
		return nil, err
	}
	var args []string
	if fp.Config != "" {
		args = append(args, "--config", fp.Config)
	}
	args = append(args, "--config", overlay)
	g, err := scratchgw.Start(ctx, scratchgw.Options{Bin: fp.Bin, Dir: dir, Addr: addr, Args: args, Env: []string{
		"AHTO_LAKE_LIMITS_QUERY_MEMORY=" + scratchgw.QueryMemory,
		"AHTO_LAKE_LIMITS_SEARCH_MEMORY=" + scratchgw.SearchMemory,
	}})
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			g.Stop()
		}
	}()
	if err := ProbeServed(ctx, g.URL, t.RepoID, t.Commit, t.Fix); err != nil {
		return nil, err
	}
	dial := fp.Dial
	if dial == nil {
		dial = func(addr string) (RunStreamer, func(), error) {
			conn, err := protocol.Dial(addr, nil)
			if err != nil {
				return nil, nil, err
			}
			return runStreamer{conn}, func() { _ = conn.Close() }, nil
		}
	}
	c, closeConn, err := dial(g.Addr)
	if err != nil {
		return nil, err
	}
	return &servedPeer{client: c, stop: func() { closeConn(); g.Stop() }}, nil
}

// copyDir copies the files below src into dst, keeping the layout.
func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(to, 0o700)
		}
		if !d.Type().IsRegular() {
			return errors.New(p + " is not a regular file")
		}
		data, err := os.ReadFile(p) //nolint:gosec // the operator's own folder
		if err != nil {
			return err
		}
		return os.WriteFile(to, data, 0o600)
	})
}

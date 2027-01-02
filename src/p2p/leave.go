package p2p

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/rs/zerolog/log"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/protocol"
)

// The ErrorInfo reasons of LeaveNetwork (RFC 0051 section 7), domain protocol.ErrorDomain.
const (
	// ReasonConfirmMismatch: confirm_peer_id is missing or is not this node's peer ID
	// (INVALID_ARGUMENT).
	ReasonConfirmMismatch = "confirm_mismatch"
	// ReasonLastCAHolder: this node holds the network's CA key and force with the
	// fingerprint was not given (FAILED_PRECONDITION).
	ReasonLastCAHolder = "last_ca_holder"
	// ReasonPathRefused: a file to delete is a link, a directory or outside the data
	// directory (FAILED_PRECONDITION); nothing was deleted.
	ReasonPathRefused = "path_refused"
	// ReasonNotStarted: the networks did not start with the change, so it was undone
	// (FAILED_PRECONDITION); the message says why.
	ReasonNotStarted = "network_not_started"
	// ReasonSignInNetwork: the network carries the gateway's sign-in (FAILED_PRECONDITION);
	// nothing was changed.
	ReasonSignInNetwork = "sign_in_network"
)

// LeaveNetwork takes this node out of a network (RFC 0051 section 7, "Revoke, leave").
//
// Everything that can refuse runs first, so a refusal changes nothing: the files to delete
// are found from the saved settings (never from the request) and each must be a regular file
// under the data directory; confirm_peer_id must be the key's peer ID; a CA key needs force
// and the log's fingerprint. Then, under the reload mutex: the settings are saved without the
// network (Ops.Forget, an atomic rename), Reload stops its node, and only when no node runs
// the network the files are deleted, by exact path. A crash after the settings write leaves
// files no settings refer to, never settings that point at deleted files; a repeat call finds
// them by the default names under the data directory and deletes them.
func (s *Server) LeaveNetwork(ctx context.Context, req *p2pv1.LeaveNetworkRequest) (*p2pv1.LeaveNetworkResponse, error) {
	if s.ops.Saved == nil || s.ops.Forget == nil {
		return nil, status.Error(codes.Unimplemented, "this gateway cannot leave a network")
	}
	id := req.GetNetwork()
	if id == "" || !validID(id) {
		return nil, status.Error(codes.InvalidArgument, "network is required, and is a network id")
	}
	if req.GetConfirmPeerId() == "" {
		return nil, protocol.ReasonStatus(codes.InvalidArgument, ReasonConfirmMismatch, "confirm_peer_id is required: this node's peer ID in the network", nil)
	}
	s.rl.mu.Lock()
	defer s.rl.mu.Unlock()
	saved, err := s.ops.Saved(ctx)
	if err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "the settings do not load: %v", err)
	}
	n, err := saved.Network(id)
	inSettings := err == nil
	if !inSettings {
		n = Network{ID: id} // a leftover of an earlier call: the default names
	}
	plan, err := planLeave(saved, n)
	if err != nil {
		return nil, err
	}
	defer plan.close()
	if !inSettings && len(plan.files) == 0 && !s.running(id) {
		return nil, status.Errorf(codes.NotFound, "this node is not in network %q and holds no files of it", id)
	}
	if err := s.confirmLeave(saved, n, plan, req, inSettings); err != nil {
		return nil, err
	}
	if on, _ := s.signIn.Load().(string); id == on { // before the save: the settings and what runs stay one state
		return nil, protocol.ReasonStatus(codes.FailedPrecondition, ReasonSignInNetwork,
			"p2p: network "+id+" carries this gateway's sign-in, which stops only with the gateway: save p2p.enabled false, restart, then leave", map[string]string{"network": id})
	}
	undo := s.begin()
	if inSettings {
		if err := s.ops.Forget(ctx, id); err != nil {
			return nil, opError(err)
		}
	}
	if err := s.reloadLocked(ctx); err != nil {
		if err = s.undone(ctx, id, err, undo); errors.As(err, new(*savedNotReloaded)) {
			err = errors.Unwrap(err)
		}
		return nil, err
	}
	if s.running(id) { // no reload hook, or the node stayed: its files are in use
		return &p2pv1.LeaveNetworkResponse{Network: id, RestartRequired: true}, protocol.ReasonStatus(codes.FailedPrecondition, ReasonReloadFailed,
			"p2p: the network's node is still running; no file was deleted", map[string]string{"restart_required": "true"})
	}
	if s.revoked != nil { // before the deletes: a failed delete must not leave the ids in memory
		s.revoked.Forget(id)
	}
	removed := 0
	for _, f := range append(plan.files, plan.late...) {
		switch err := plan.root.Remove(f.rel); {
		case err == nil:
			removed++
		case !errors.Is(err, fs.ErrNotExist):
			return nil, status.Errorf(codes.Internal, "the network is left; a file could not be deleted (call again): %v", err)
		}
	}
	for _, k := range plan.kept {
		log.Info().Str("network", id).Msg("p2p: leave kept a file another network names: " + k)
	}
	return &p2pv1.LeaveNetworkResponse{Network: id, FilesRemoved: uint32(removed)}, nil //nolint:gosec // a handful of files
}

// leaveFile is a file of a network that exists: rel is its name under the data directory.
type leaveFile struct {
	kind string // key, log, psk, ca, revoked, seen, addrs
	rel  string
}

// leavePlan is the files LeaveNetwork deletes, each checked, and the data directory they are in.
type leavePlan struct {
	root  *os.Root
	dir   string
	files []leaveFile
	late  []leaveFile       // the seen and addrs files when missing: the node may write them as it closes
	has   map[string]string // kind -> rel, for the files that exist
	kept  []string          // "<kind> file <rel>: <why>", files another network names too
}

func (p *leavePlan) close() {
	if p.root != nil {
		_ = p.root.Close()
	}
}

// planLeave names the files of network n from the settings s and checks each: it must be
// inside the data directory (no `..`, no link on the way: os.Root), and Lstat must say a
// regular file. A missing file is skipped. A file another saved network names too is kept: it
// is left out of the plan and listed in kept. A link, a directory or a path outside is refused.
// Nothing is followed and nothing is deleted here.
func planLeave(s Settings, n Network) (*leavePlan, error) {
	p := &leavePlan{has: map[string]string{}}
	dir, err := filepath.Abs(s.Dir)
	if err != nil || s.Dir == "" {
		return nil, status.Error(codes.FailedPrecondition, "p2p.dir is not set: no data directory to delete from")
	}
	p.dir = dir
	root, err := os.OpenRoot(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return p, nil // no data directory, no files
		}
		return nil, status.Errorf(codes.Internal, "the data directory does not open: %v", err)
	}
	p.root = root
	// A file another network keeps is not this network's to delete, whatever its name here.
	others := map[string]string{} // cleaned path -> "<kind> file of network <id>"
	for _, o := range s.Networks {
		if o.ID == n.ID {
			continue
		}
		for _, f := range s.Files(o) {
			others[f.Path] = f.Kind + " file of network " + o.ID
		}
	}
	named := s.Files(n)
	for _, f := range named {
		abs := f.Path // cleaned and absolute (Files)
		who, shared := others[abs]
		rel, err := filepath.Rel(dir, abs)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			p.close()
			return nil, pathRefused(f.Kind, "is outside the data directory")
		}
		fi, err := root.Lstat(rel)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if (f.Kind == "seen" || f.Kind == "addrs") && !shared {
				p.late = append(p.late, leaveFile{kind: f.Kind, rel: rel})
			}
			continue
		case err != nil: // a link on the way that leaves the directory
			p.close()
			return nil, pathRefused(f.Kind, "cannot be checked inside the data directory")
		case !fi.Mode().IsRegular():
			p.close()
			return nil, pathRefused(f.Kind, "is not a regular file (a link or a directory)")
		}
		if shared {
			p.kept = append(p.kept, f.Kind+" file "+rel+": it is also the "+who)
			if f.Kind == "key" { // still this node's key: confirm_peer_id is checked against it
				p.has[f.Kind] = rel
			}
			continue
		}
		if slices.ContainsFunc(p.files, func(x leaveFile) bool { return x.rel == rel }) {
			continue
		}
		p.files = append(p.files, leaveFile{kind: f.Kind, rel: rel})
		p.has[f.Kind] = rel
	}
	return p, nil
}

func pathRefused(kind, why string) error {
	return protocol.ReasonStatus(codes.FailedPrecondition, ReasonPathRefused,
		fmt.Sprintf("p2p: the %s file %s; nothing was deleted", kind, why), nil)
}

// confirmLeave checks confirm_peer_id against the key, and the CA key against force.
func (s *Server) confirmLeave(saved Settings, n Network, plan *leavePlan, req *p2pv1.LeaveNetworkRequest, inSettings bool) error {
	switch {
	case plan.has["key"] != "":
		_, pid, err := LoadKey(filepath.Join(plan.dir, plan.has["key"]), false)
		if err != nil {
			return status.Errorf(codes.FailedPrecondition, "the node key does not load, so confirm_peer_id cannot be checked: %v", err)
		}
		if pid.String() != req.GetConfirmPeerId() {
			return protocol.ReasonStatus(codes.InvalidArgument, ReasonConfirmMismatch, "confirm_peer_id is not this node's peer ID in the network; nothing was deleted", nil)
		}
	case inSettings:
		return protocol.ReasonStatus(codes.InvalidArgument, ReasonConfirmMismatch, "the node key is not there, so confirm_peer_id cannot be checked; nothing was deleted", nil)
	} // a leftover with no key has nothing to confirm against: its files belong to no network
	if plan.has["ca"] == "" {
		return nil
	}
	var fp string
	if rel := plan.has["log"]; rel != "" {
		var ca []byte
		if n.CA != "" {
			ca, _ = ParseCA(n.CA)
		}
		if l, err := LoadLog(filepath.Join(plan.dir, rel), n.ID, ca, ""); err == nil {
			fp = l.Fingerprint()
		}
	}
	if !req.GetForce() || fp == "" || !strings.EqualFold(strings.TrimSpace(req.GetConfirmCaFingerprint()), fp) {
		return protocol.ReasonStatus(codes.FailedPrecondition, ReasonLastCAHolder,
			"p2p: this node holds the CA key of the network; deleting it ends the network for good. To leave anyway, set force and confirm_ca_fingerprint to the network's fingerprint", nil)
	}
	return nil
}

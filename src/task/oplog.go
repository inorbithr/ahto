package task

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// The op log is one log for everything ahto signs and syncs (RFC 0066): tasks today,
// artifacts next. An op names what it is about with Scope, and the scope is part of
// the hash. This file is the one place that knows the op shape, its hash and the
// rule that ties a kind to a scope.

// op is one entry of the op log.
type op struct {
	ID, Peer string
	Seq      int64
	HLC      string
	Task     string // the target: a task id, or an artifact id for an artifact.* kind
	Kind     string
	Body     string
	Sig      []byte

	// Scope, Network and PrevHash are the v3 fields of the hash (RFC 0056 2.1, RFC 0066).
	// An op with no Scope is a v1 op: it keeps the hash it always had and the three
	// fields stay empty.
	Scope    string
	Network  string
	PrevHash string
}

const (
	// scopeArtifact prefixes the scope of every artifact.* op; scopeProject is reserved.
	scopeArtifact = "artifact:"
	scopeProject  = "project:"
	// artifactKindPrefix starts every artifact op kind.
	artifactKindPrefix = "artifact."
	// hashV3 starts the v3 hash input.
	hashV3 = "ahto-op-v3"
)

// taskOps is the one condition that keeps artifact ops out of what speaks of tasks: export,
// history and watch carry task ops only (an artifact op is private to the artifact service,
// and import refuses a scoped op).
const taskOps = `kind NOT LIKE 'artifact.%'`

// errBadScope is the refusal of a kind in the wrong scope.
var errBadScope = errors.New("bad_scope")

// artifactKinds are the kinds RFC 0066 gives the artifact scope: the ones phase 2 writes (artifact.go),
// artifact.state (phase 8) and the two reserved ones, so the scope check passes them and the
// kind check names the refusal. checkOp still refuses them on import (a scoped op comes with
// the chain checks), so none is imported.
var artifactKinds = []string{kindCreate, kindVersion, kindComment, kindResolve, kindRetitle, kindPrivate, kindRemove,
	kindApprove, kindRole, kindCosign, kindMigrateFlr, kindState, kindEffect, kindLease}

// hash is the op_id of the op's fields. v1 (no scope) is sha256 of
// "peer\nseq\nhlc\ntask\nkind\nbody"; v3 is sha256 of
// "ahto-op-v3\nnetwork\nscope\npeer\nseq\nprev_hash\nhlc\ntarget\nkind\nbody". A task
// op's scope is its root task id, so its bytes are RFC 0056's.
func (o *op) hash() string {
	var sum [sha256.Size]byte
	if o.Scope == "" {
		sum = sha256.Sum256(fmt.Appendf(nil, "%s\n%d\n%s\n%s\n%s\n%s", o.Peer, o.Seq, o.HLC, o.Task, o.Kind, o.Body))
	} else {
		sum = sha256.Sum256(fmt.Appendf(nil, "%s\n%s\n%s\n%s\n%d\n%s\n%s\n%s\n%s\n%s",
			hashV3, o.Network, o.Scope, o.Peer, o.Seq, o.PrevHash, o.HLC, o.Task, o.Kind, o.Body))
	}
	return hex.EncodeToString(sum[:])
}

// checkScope refuses a kind in the wrong scope: artifact.* ops live in "artifact:<id>"
// and name that artifact, every other kind lives in a task tree. A v1 op has no scope
// and no v3 fields. Task ids never hold ':' (they are ULIDs; TestTaskIDsHaveNoColon pins
// it), so the three scope spellings cannot collide.
func checkScope(o *op) error {
	if o.Scope == "" {
		if o.Network != "" || o.PrevHash != "" {
			return fmt.Errorf("%w: network and prev_hash need a scope", errBadScope)
		}
		if strings.HasPrefix(o.Kind, artifactKindPrefix) {
			return fmt.Errorf("%w: %s needs scope artifact:<id>", errBadScope, o.Kind)
		}
		return nil
	}
	switch {
	case strings.HasPrefix(o.Scope, scopeArtifact):
		id := o.Scope[len(scopeArtifact):]
		if !slices.Contains(artifactKinds, o.Kind) || id == "" || id != o.Task {
			return fmt.Errorf("%w: scope %q holds only artifact.* ops on that artifact", errBadScope, o.Scope)
		}
	case strings.HasPrefix(o.Scope, scopeProject):
		return fmt.Errorf("%w: scope %q is reserved", errBadScope, o.Scope)
	default:
		if strings.HasPrefix(o.Kind, artifactKindPrefix) || strings.Contains(o.Scope, ":") {
			return fmt.Errorf("%w: a task scope holds only task ops", errBadScope)
		}
	}
	return nil
}

const opColumns = `op_id, peer_id, seq, hlc, task_id, kind, CAST(body AS VARCHAR), sig, COALESCE(scope, ''), COALESCE(network, ''), COALESCE(prev_hash, '')`

// scanOp reads opColumns, then extra.
func scanOp(sc scanner, extra ...any) (*op, error) {
	var o op
	if err := sc.Scan(append([]any{&o.ID, &o.Peer, &o.Seq, &o.HLC, &o.Task, &o.Kind, &o.Body, &o.Sig, &o.Scope, &o.Network, &o.PrevHash}, extra...)...); err != nil {
		return nil, err
	}
	return &o, nil
}

// values are the op's columns in table order, for an insert or the appender.
func (o *op) values(body any) []any {
	return []any{o.ID, o.Peer, o.Seq, o.HLC, o.Task, o.Kind, body, o.Sig, o.Scope, o.Network, o.PrevHash}
}

func insertOp(ctx context.Context, x execer, o *op) error {
	if o.Scope == "" {
		// A v1 op leaves the three v3 columns at their default: no extra arguments on the write path.
		_, err := x.ExecContext(ctx, `INSERT INTO task_ops (op_id, peer_id, seq, hlc, task_id, kind, body, sig) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			o.ID, o.Peer, o.Seq, o.HLC, o.Task, o.Kind, o.Body, o.Sig)
		return err
	}
	_, err := x.ExecContext(ctx, `INSERT INTO task_ops VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, o.values(o.Body)...)
	return err
}
